package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// CommandRunner permits offline command inspection and keeps all live access
// behind the same fail-closed adapter used by the state machine.
type CommandRunner interface {
	Run(context.Context, string, string, ...string) (string, string, error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, stdin, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	// Kubernetes objects can embed credentials in Helm values or status. Capture
	// stdout for parsing instead of mirroring raw objects into archived pod logs.
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

type KubeOps struct {
	cfg             Config
	runner          CommandRunner
	pollInterval    time.Duration
	backupTimeout   time.Duration
	recoveryTimeout time.Duration
	currentBackup   BackupInfo
}

func NewKubeOps(cfg Config, runner CommandRunner) *KubeOps {
	return &KubeOps{cfg: cfg, runner: runner, pollInterval: 5 * time.Second, backupTimeout: 30 * time.Minute, recoveryTimeout: 45 * time.Minute}
}

func (k *KubeOps) kubectl(ctx context.Context, namespace, stdin string, args ...string) (string, error) {
	all := []string{"-n", namespace}
	all = append(all, args...)
	stdout, stderr, err := k.runner.Run(ctx, stdin, k.cfg.Kubectl, all...)
	if err != nil {
		return stdout, fmt.Errorf("kubectl %s: %w: %s", strings.Join(args, " "), err, redact(strings.TrimSpace(stderr)))
	}
	return stdout, nil
}

func (k *KubeOps) get(ctx context.Context, namespace, resource, name string) (map[string]any, error) {
	args := []string{"get", resource}
	if name != "" {
		args = append(args, name)
	}
	args = append(args, "-o", "json")
	raw, err := k.kubectl(ctx, namespace, "", args...)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(raw), &object); err != nil {
		return nil, fmt.Errorf("decode %s/%s: %w", resource, name, err)
	}
	return object, nil
}

func nested(object map[string]any, path ...string) any {
	var current any = object
	for _, part := range path {
		mapping, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = mapping[part]
	}
	return current
}

func stringAt(object map[string]any, path ...string) string {
	value, _ := nested(object, path...).(string)
	return value
}

func intAt(object map[string]any, path ...string) int {
	switch value := nested(object, path...).(type) {
	case float64:
		return int(value)
	case int:
		return value
	default:
		return 0
	}
}

func boolAt(object map[string]any, path ...string) bool {
	value, _ := nested(object, path...).(bool)
	return value
}

func listAt(object map[string]any, path ...string) []any {
	value, _ := nested(object, path...).([]any)
	return value
}

func hasAt(object map[string]any, path ...string) bool {
	return nested(object, path...) != nil
}

func parsePlugins(object map[string]any) ([]BarmanPlugin, error) {
	var plugins []BarmanPlugin
	for _, raw := range listAt(object, "spec", "plugins") {
		entry, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid Cluster plugin entry")
		}
		plugin := BarmanPlugin{
			Name:             stringAt(entry, "name"),
			IsWALArchiver:    boolAt(entry, "isWALArchiver"),
			BarmanObjectName: stringAt(entry, "parameters", "barmanObjectName"),
			ServerName:       stringAt(entry, "parameters", "serverName"),
		}
		if plugin.Name != barmanPluginName || !plugin.IsWALArchiver || plugin.BarmanObjectName != resetObjectStore || plugin.ServerName == "" {
			return nil, fmt.Errorf("unexpected Cluster plugin configuration: %+v", plugin)
		}
		plugins = append(plugins, plugin)
	}
	if len(plugins) > 1 {
		return nil, fmt.Errorf("expected at most one Barman plugin, got %d", len(plugins))
	}
	return plugins, nil
}

func validateRecoveryCreation(object map[string]any) error {
	if hasAt(object, "spec", "bootstrap", "initdb") {
		return fmt.Errorf("initdb is forbidden in reset recovery")
	}
	if stringAt(object, "spec", "bootstrap", "recovery", "backup", "name") != resetBackupName {
		return fmt.Errorf("Cluster bootstrap must recover %s", resetBackupName)
	}
	if hasAt(object, "spec", "bootstrap", "recovery", "recoveryTarget", "targetImmediate") {
		return fmt.Errorf("static targetImmediate is forbidden")
	}
	plugins, err := parsePlugins(object)
	if err != nil {
		return err
	}
	if len(plugins) != 0 {
		return fmt.Errorf("recovery creation must be plugin-free")
	}
	if intAt(object, "spec", "instances") != 3 {
		return fmt.Errorf("recovery must request three instances")
	}
	return nil
}

func validateHealthyCluster(object map[string]any) error {
	if intAt(object, "spec", "instances") != 3 || intAt(object, "status", "readyInstances") != 3 || intAt(object, "status", "instances") != 3 {
		return fmt.Errorf("Cluster does not have three healthy instances")
	}
	if phase := stringAt(object, "status", "phase"); phase != "Cluster in healthy state" {
		return fmt.Errorf("Cluster phase %q is not healthy", phase)
	}
	return nil
}

func validatePlatformApplication(application map[string]any) error {
	if !boolAt(application, "spec", "syncPolicy", "automated", "selfHeal") {
		return fmt.Errorf("platform Application automated.selfHeal must be true")
	}
	if status := stringAt(application, "status", "sync", "status"); status != "Synced" {
		return fmt.Errorf("platform Application sync status %q does not prove the live recovery-only bootstrap matches Git", status)
	}
	return nil
}

func (k *KubeOps) pvcUIDs(ctx context.Context) (map[string]string, error) {
	list, err := k.get(ctx, k.cfg.Namespace, "pvc", "")
	if err != nil {
		return nil, err
	}
	result := map[string]string{}
	for _, raw := range listAt(list, "items") {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		labels, _ := nested(item, "metadata", "labels").(map[string]any)
		if labels["cnpg.io/cluster"] != resetClusterName {
			continue
		}
		name := stringAt(item, "metadata", "name")
		if name == "postgresql-1" || name == "postgresql-2" || name == "postgresql-3" {
			result[name] = stringAt(item, "metadata", "uid")
		}
	}
	for _, expected := range []string{"postgresql-1", "postgresql-2", "postgresql-3"} {
		if result[expected] == "" {
			return nil, fmt.Errorf("required CNPG PVC %s is missing", expected)
		}
	}
	return result, nil
}

func (k *KubeOps) ValidateSource(ctx context.Context) (SourceState, error) {
	var source SourceState
	application, err := k.get(ctx, "argocd", "application", "inari-e2e-platform-config")
	if err != nil {
		return source, err
	}
	if err := validatePlatformApplication(application); err != nil {
		return source, err
	}
	cluster, err := k.get(ctx, k.cfg.Namespace, "cluster", resetClusterName)
	if err != nil {
		return source, err
	}
	if stringAt(cluster, "metadata", "deletionTimestamp") != "" {
		return source, fmt.Errorf("source Cluster is already deleting")
	}
	if err := validateHealthyCluster(cluster); err != nil {
		return source, err
	}
	annotations, _ := nested(cluster, "metadata", "annotations").(map[string]any)
	if annotations["e2e.inari.io/allow-nightly-reset"] != "true" {
		return source, fmt.Errorf("Cluster lacks explicit nightly-reset consent")
	}
	if annotations["helm.sh/resource-policy"] != nil || annotations["argocd.argoproj.io/sync-options"] != nil || annotations["cnpg.io/skipEmptyWalArchiveCheck"] != nil {
		return source, fmt.Errorf("protected or unsafe Cluster cannot be reset")
	}
	if hasAt(cluster, "spec", "bootstrap", "initdb") || stringAt(cluster, "spec", "bootstrap", "recovery", "backup", "name") != resetBackupName {
		return source, fmt.Errorf("source does not carry the recovery-only Git bootstrap")
	}
	plugins, err := parsePlugins(cluster)
	if err != nil {
		return source, err
	}
	serverName := resetClusterName
	if len(plugins) == 1 {
		serverName = plugins[0].ServerName
	}
	externalSecret, err := k.get(ctx, k.cfg.Namespace, "externalsecret", "cnpg-backup-garage")
	if err != nil {
		return source, fmt.Errorf("backup ExternalSecret unavailable: %w", err)
	}
	if !externalSecretReady(externalSecret) {
		return source, fmt.Errorf("backup ExternalSecret is not Ready")
	}
	if _, err := k.get(ctx, k.cfg.Namespace, "objectstore", resetObjectStore); err != nil {
		return source, fmt.Errorf("backup ObjectStore unavailable: %w", err)
	}
	pvcUIDs, err := k.pvcUIDs(ctx)
	if err != nil {
		return source, err
	}
	source = SourceState{ClusterUID: stringAt(cluster, "metadata", "uid"), ServerName: serverName, Plugins: plugins, PVCUIDs: pvcUIDs}
	if source.ClusterUID == "" {
		return source, fmt.Errorf("source Cluster UID is empty")
	}
	return source, nil
}

func selectorForWorkload(object map[string]any) (map[string]string, error) {
	raw, ok := nested(object, "spec", "selector", "matchLabels").(map[string]any)
	if !ok || len(raw) == 0 {
		return nil, fmt.Errorf("workload has no exact pod selector")
	}
	selector := map[string]string{}
	for key, value := range raw {
		text, ok := value.(string)
		if !ok || text == "" {
			return nil, fmt.Errorf("workload selector %q is invalid", key)
		}
		selector[key] = text
	}
	return selector, nil
}

func selectorString(selector map[string]string) string {
	keys := make([]string, 0, len(selector))
	for key := range selector {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+selector[key])
	}
	return strings.Join(parts, ",")
}

func labelsYAML(selector map[string]string, indent string) string {
	keys := make([]string, 0, len(selector))
	for key := range selector {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	for _, key := range keys {
		builder.WriteString(indent + key + ": " + strconv.Quote(selector[key]) + "\n")
	}
	return builder.String()
}

func (k *KubeOps) Quiesce(ctx context.Context, runID string) (QuiesceState, error) {
	var state QuiesceState
	workloads := []struct {
		resource string
		name     string
	}{{"deployment", "inari-server"}, {"deployment", "openfga"}, {"statefulset", "keycloak"}}
	fragment := runID
	if len(fragment) > 8 {
		fragment = fragment[:8]
	}
	for index, workload := range workloads {
		object, err := k.get(ctx, k.cfg.Namespace, workload.resource, workload.name)
		if err != nil {
			return state, err
		}
		selector, err := selectorForWorkload(object)
		if err != nil {
			return state, fmt.Errorf("%s/%s: %w", workload.resource, workload.name, err)
		}
		pods, err := k.get(ctx, k.cfg.Namespace, "pods", "")
		if err != nil {
			return state, err
		}
		matched := 0
		for _, raw := range listAt(pods, "items") {
			pod, _ := raw.(map[string]any)
			labels, _ := nested(pod, "metadata", "labels").(map[string]any)
			matches := true
			for key, value := range selector {
				if labels[key] != value {
					matches = false
					break
				}
			}
			if matches {
				matched++
				state.PodNames = append(state.PodNames, stringAt(pod, "metadata", "name"))
			}
		}
		if matched == 0 {
			return state, fmt.Errorf("%s/%s selects no application pods", workload.resource, workload.name)
		}
		name := fmt.Sprintf("e2e-reset-%s-%d", fragment, index)
		manifest := "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata:\n  name: " + name + "\n  namespace: " + k.cfg.Namespace + "\n  labels:\n    e2e.inari.io/reset-run: " + strconv.Quote(runID) + "\nspec:\n  podSelector:\n    matchLabels:\n" + labelsYAML(selector, "      ") + "  policyTypes: [\"Ingress\", \"Egress\"]\n"
		if _, err := k.kubectl(ctx, k.cfg.Namespace, manifest, "apply", "-f", "-"); err != nil {
			return state, err
		}
		state.PolicyNames = append(state.PolicyNames, name)
	}
	return state, nil
}

func (k *KubeOps) Unquiesce(ctx context.Context, state QuiesceState) error {
	var errs []error
	for _, name := range state.PolicyNames {
		if _, err := k.kubectl(ctx, k.cfg.Namespace, "", "delete", "networkpolicy", name, "--wait=false", "--ignore-not-found=true"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (k *KubeOps) RecycleClients(ctx context.Context, state QuiesceState) error {
	var errs []error
	for _, name := range state.PodNames {
		if name == "" {
			continue
		}
		if _, err := k.kubectl(ctx, k.cfg.Namespace, "", "delete", "pod", name, "--wait=false", "--ignore-not-found=true"); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func sqlLiteral(value string) (string, error) {
	if strings.ContainsRune(value, '\x00') {
		return "", fmt.Errorf("SQL value contains NUL")
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'", nil
}

func (k *KubeOps) primaryPod(ctx context.Context) (string, error) {
	pods, err := k.get(ctx, k.cfg.Namespace, "pods", "")
	if err != nil {
		return "", err
	}
	var names []string
	for _, raw := range listAt(pods, "items") {
		pod, _ := raw.(map[string]any)
		labels, _ := nested(pod, "metadata", "labels").(map[string]any)
		if labels["cnpg.io/cluster"] == resetClusterName && labels["cnpg.io/instanceRole"] == "primary" {
			names = append(names, stringAt(pod, "metadata", "name"))
		}
	}
	if len(names) != 1 {
		return "", fmt.Errorf("expected exactly one CNPG primary pod, got %d", len(names))
	}
	return names[0], nil
}

func (k *KubeOps) psql(ctx context.Context, database, sql string) (string, error) {
	pod, err := k.primaryPod(ctx)
	if err != nil {
		return "", err
	}
	return k.kubectl(ctx, k.cfg.Namespace, "", "exec", "-i", pod, "-c", "postgres", "--", "psql", "-U", "postgres", "-d", database, "-v", "ON_ERROR_STOP=1", "-At", "-F", "|", "-c", sql)
}

func parseMarkerRow(raw string, runID string) (Marker, error) {
	var marker Marker
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		parts := strings.Split(strings.TrimSpace(line), "|")
		if len(parts) != 4 {
			continue
		}
		epoch, err := strconv.ParseInt(parts[3], 10, 64)
		if err != nil {
			continue
		}
		marker = Marker{RunID: parts[0], Nonce: parts[1], SourceClusterUID: parts[2], CommittedAt: time.Unix(epoch, 0).UTC()}
		if marker.RunID != runID || marker.Nonce == "" || marker.SourceClusterUID == "" {
			return marker, fmt.Errorf("marker identity is incomplete or belongs to another run")
		}
		return marker, nil
	}
	return marker, fmt.Errorf("marker row was not returned")
}

func (k *KubeOps) WriteMarker(ctx context.Context, runID, nonce, sourceUID string) (Marker, error) {
	runSQL, _ := sqlLiteral(runID)
	nonceSQL, _ := sqlLiteral(nonce)
	uidSQL, _ := sqlLiteral(sourceUID)
	sql := "BEGIN; " +
		"CREATE TABLE IF NOT EXISTS public.e2e_nightly_reset_markers (run_id text PRIMARY KEY, nonce text NOT NULL, source_cluster_uid text NOT NULL, committed_at timestamptz NOT NULL DEFAULT clock_timestamp()); " +
		"INSERT INTO public.e2e_nightly_reset_markers (run_id,nonce,source_cluster_uid) VALUES (" + runSQL + "," + nonceSQL + "," + uidSQL + ") ON CONFLICT (run_id) DO NOTHING; " +
		"COMMIT; SELECT run_id,nonce,source_cluster_uid,extract(epoch from committed_at)::bigint FROM public.e2e_nightly_reset_markers WHERE run_id=" + runSQL + ";"
	raw, err := k.psql(ctx, "inari", sql)
	if err != nil {
		return Marker{}, err
	}
	marker, err := parseMarkerRow(raw, runID)
	if err != nil {
		return marker, err
	}
	if marker.Nonce != nonce || marker.SourceClusterUID != sourceUID {
		return marker, fmt.Errorf("marker row does not match this run/source")
	}
	lsnRaw, err := k.psql(ctx, "inari", "SELECT pg_current_wal_lsn(), pg_switch_wal();")
	if err != nil {
		return marker, err
	}
	marker.LSN = strings.TrimSpace(strings.Split(lsnRaw, "\n")[0])
	return marker, nil
}

func (k *KubeOps) EnsureSourcePlugin(ctx context.Context, serverName string) error {
	return k.SetPlugins(ctx, []BarmanPlugin{{Name: barmanPluginName, IsWALArchiver: true, BarmanObjectName: resetObjectStore, ServerName: serverName}})
}

func (k *KubeOps) SetPlugins(ctx context.Context, plugins []BarmanPlugin) error {
	manifest := "apiVersion: postgresql.cnpg.io/v1\nkind: Cluster\nmetadata:\n  name: postgresql\n  namespace: " + k.cfg.Namespace + "\nspec:\n  plugins:"
	if len(plugins) == 0 {
		manifest += " []\n"
	} else {
		if len(plugins) != 1 {
			return fmt.Errorf("exactly zero or one Barman plugin is supported")
		}
		plugin := plugins[0]
		if plugin.Name != barmanPluginName || !plugin.IsWALArchiver || plugin.BarmanObjectName != resetObjectStore || plugin.ServerName == "" {
			return fmt.Errorf("invalid plugin configuration: %+v", plugin)
		}
		manifest += "\n    - name: " + barmanPluginName + "\n      isWALArchiver: true\n      parameters:\n        barmanObjectName: " + resetObjectStore + "\n        serverName: " + strconv.Quote(plugin.ServerName) + "\n"
	}
	_, err := k.kubectl(ctx, k.cfg.Namespace, manifest, "apply", "--server-side", "--field-manager="+resetFieldManager, "--force-conflicts", "-f", "-")
	return err
}

func parseBackupObject(object map[string]any) BackupInfo {
	labels, _ := nested(object, "metadata", "labels").(map[string]any)
	runID, _ := labels["e2e.inari.io/reset-run"].(string)
	started, _ := time.Parse(time.RFC3339, stringAt(object, "status", "startedAt"))
	stopped, _ := time.Parse(time.RFC3339, stringAt(object, "status", "stoppedAt"))
	return BackupInfo{
		UID:         stringAt(object, "metadata", "uid"),
		Name:        stringAt(object, "metadata", "name"),
		RunID:       runID,
		ClusterName: stringAt(object, "spec", "cluster", "name"),
		Method:      stringAt(object, "spec", "method"),
		Target:      stringAt(object, "spec", "target"),
		Phase:       stringAt(object, "status", "phase"),
		BackupID:    stringAt(object, "status", "backupId"),
		ServerName:  stringAt(object, "status", "serverName"),
		StartedAt:   started,
		StoppedAt:   stopped,
	}
}

func (k *KubeOps) deleteWithUID(ctx context.Context, apiPath, uid string) error {
	if uid == "" {
		return fmt.Errorf("refusing to delete %s without a UID precondition", apiPath)
	}
	options := map[string]any{
		"apiVersion":        "v1",
		"kind":              "DeleteOptions",
		"preconditions":     map[string]string{"uid": uid},
		"propagationPolicy": "Background",
	}
	raw, err := json.Marshal(options)
	if err != nil {
		return fmt.Errorf("encode delete preconditions for %s: %w", apiPath, err)
	}
	_, err = k.kubectl(ctx, k.cfg.Namespace, string(raw), "delete", "--raw", apiPath, "-f", "-")
	return err
}

func (k *KubeOps) ReplaceBackup(ctx context.Context, marker Marker, source SourceState) (BackupInfo, string, error) {
	var previousUID string
	existing, err := k.get(ctx, k.cfg.Namespace, "backup", resetBackupName)
	if err != nil && !isNotFoundError(err) {
		return BackupInfo{}, "", fmt.Errorf("read previous current Backup: %w", err)
	}
	if err == nil {
		previousUID = stringAt(existing, "metadata", "uid")
		if err := k.deleteWithUID(ctx, "/apis/postgresql.cnpg.io/v1/namespaces/"+k.cfg.Namespace+"/backups/"+resetBackupName, previousUID); err != nil {
			return BackupInfo{}, previousUID, err
		}
		deleteDeadline := time.Now().Add(10 * time.Minute)
		for {
			current, getErr := k.get(ctx, k.cfg.Namespace, "backup", resetBackupName)
			if isNotFoundError(getErr) {
				break
			}
			if getErr != nil {
				return BackupInfo{}, previousUID, getErr
			}
			if stringAt(current, "metadata", "uid") != previousUID {
				return BackupInfo{}, previousUID, fmt.Errorf("previous Backup was replaced concurrently during deletion")
			}
			if time.Now().After(deleteDeadline) {
				return BackupInfo{}, previousUID, fmt.Errorf("timed out waiting for previous Backup deletion")
			}
			select {
			case <-ctx.Done():
				return BackupInfo{}, previousUID, ctx.Err()
			case <-time.After(k.pollInterval):
			}
		}
	}
	manifest := "apiVersion: postgresql.cnpg.io/v1\nkind: Backup\nmetadata:\n  name: " + resetBackupName + "\n  namespace: " + k.cfg.Namespace + "\n  labels:\n    e2e.inari.io/reset-run: " + strconv.Quote(marker.RunID) + "\nspec:\n  method: plugin\n  target: primary\n  cluster:\n    name: postgresql\n"
	if _, err := k.kubectl(ctx, k.cfg.Namespace, manifest, "create", "-f", "-"); err != nil {
		return BackupInfo{}, previousUID, err
	}
	deadline := time.Now().Add(k.backupTimeout)
	for {
		object, err := k.get(ctx, k.cfg.Namespace, "backup", resetBackupName)
		if err == nil {
			backup := parseBackupObject(object)
			if backup.Phase == "completed" {
				k.currentBackup = backup
				return backup, previousUID, nil
			}
			if strings.EqualFold(backup.Phase, "failed") {
				return backup, previousUID, nil
			}
		}
		if time.Now().After(deadline) {
			return BackupInfo{}, previousUID, fmt.Errorf("timed out waiting for fresh completed Backup")
		}
		select {
		case <-ctx.Done():
			return BackupInfo{}, previousUID, ctx.Err()
		case <-time.After(k.pollInterval):
		}
	}
}

func (k *KubeOps) validateCurrentBackup(ctx context.Context, expected BackupInfo) error {
	if expected.UID == "" || expected.BackupID == "" {
		return fmt.Errorf("validated Backup identity is missing")
	}
	object, err := k.get(ctx, k.cfg.Namespace, "backup", resetBackupName)
	if err != nil {
		return err
	}
	current := parseBackupObject(object)
	if current.UID != expected.UID || current.BackupID != expected.BackupID || current.RunID != expected.RunID || current.ServerName != expected.ServerName {
		return fmt.Errorf("current Backup identity changed immediately before deletion")
	}
	if current.Phase != "completed" {
		return fmt.Errorf("current Backup is no longer completed")
	}
	return nil
}

func externalSecretReady(object map[string]any) bool {
	for _, raw := range listAt(object, "status", "conditions") {
		condition, _ := raw.(map[string]any)
		if stringAt(condition, "type") == "Ready" && stringAt(condition, "status") == "True" {
			return true
		}
	}
	return false
}

func isNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "notfound") || strings.Contains(text, "not found")
}

func (k *KubeOps) DeleteSource(ctx context.Context, source SourceState) (bool, error) {
	application, err := k.get(ctx, "argocd", "application", "inari-e2e-platform-config")
	if err != nil {
		return false, err
	}
	if err := validatePlatformApplication(application); err != nil {
		return false, fmt.Errorf("platform Application guards changed before deletion: %w", err)
	}
	if err := k.validateCurrentBackup(ctx, k.currentBackup); err != nil {
		return false, err
	}
	cluster, err := k.get(ctx, k.cfg.Namespace, "cluster", resetClusterName)
	if err != nil {
		return false, err
	}
	if stringAt(cluster, "metadata", "uid") != source.ClusterUID {
		return false, fmt.Errorf("source Cluster UID changed before deletion")
	}
	annotations, _ := nested(cluster, "metadata", "annotations").(map[string]any)
	if annotations["e2e.inari.io/allow-nightly-reset"] != "true" || annotations["helm.sh/resource-policy"] != nil || annotations["argocd.argoproj.io/sync-options"] != nil || annotations["cnpg.io/skipEmptyWalArchiveCheck"] != nil {
		return false, fmt.Errorf("source reset consent or data protection changed before deletion")
	}
	if hasAt(cluster, "spec", "bootstrap", "initdb") || stringAt(cluster, "spec", "bootstrap", "recovery", "backup", "name") != resetBackupName {
		return false, fmt.Errorf("source bootstrap changed before deletion")
	}
	if err := k.deleteWithUID(ctx, "/apis/postgresql.cnpg.io/v1/namespaces/"+k.cfg.Namespace+"/clusters/"+resetClusterName, source.ClusterUID); err != nil {
		return true, fmt.Errorf("delete may have been accepted; entering quarantine: %w", err)
	}
	deadline := time.Now().Add(10 * time.Minute)
	for {
		cluster, err = k.get(ctx, k.cfg.Namespace, "cluster", resetClusterName)
		if err != nil {
			if isNotFoundError(err) {
				break
			}
		} else if stringAt(cluster, "metadata", "uid") != source.ClusterUID {
			break
		}
		if time.Now().After(deadline) {
			return true, fmt.Errorf("source Cluster UID did not disappear")
		}
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-time.After(k.pollInterval):
		}
	}
	for name, oldUID := range source.PVCUIDs {
		pvc, err := k.get(ctx, k.cfg.Namespace, "pvc", name)
		if err != nil {
			continue
		}
		if stringAt(pvc, "metadata", "uid") == oldUID {
			if err := k.deleteWithUID(ctx, "/api/v1/namespaces/"+k.cfg.Namespace+"/persistentvolumeclaims/"+name, oldUID); err != nil {
				return true, fmt.Errorf("delete old PVC %s: %w", name, err)
			}
		}
	}
	return true, nil
}

func (k *KubeOps) validateStableServices(ctx context.Context) error {
	for _, service := range []string{"postgresql-rw", "postgresql-ro", "postgresql-r"} {
		if _, err := k.get(ctx, k.cfg.Namespace, "service", service); err != nil {
			return fmt.Errorf("stable service %s unavailable: %w", service, err)
		}
	}
	return nil
}

func (k *KubeOps) WaitRecovery(ctx context.Context, source SourceState, backup BackupInfo) (RestoreState, error) {
	deadline := time.Now().Add(k.recoveryTimeout)
	for {
		cluster, err := k.get(ctx, k.cfg.Namespace, "cluster", resetClusterName)
		if err == nil {
			uid := stringAt(cluster, "metadata", "uid")
			if uid != "" && uid != source.ClusterUID {
				if err := validateRecoveryCreation(cluster); err != nil {
					return RestoreState{}, err
				}
				if err := validateHealthyCluster(cluster); err == nil {
					application, err := k.get(ctx, "argocd", "application", "inari-e2e-platform-config")
					if err != nil {
						return RestoreState{}, err
					}
					if err := validatePlatformApplication(application); err != nil {
						return RestoreState{}, err
					}
					currentBackup, err := k.get(ctx, k.cfg.Namespace, "backup", resetBackupName)
					if err != nil {
						return RestoreState{}, err
					}
					if stringAt(currentBackup, "metadata", "uid") != backup.UID {
						return RestoreState{}, fmt.Errorf("current Backup UID changed during recovery")
					}
					pvcs, err := k.pvcUIDs(ctx)
					if err != nil {
						return RestoreState{}, err
					}
					for name, uid := range pvcs {
						if source.PVCUIDs[name] == uid {
							return RestoreState{}, fmt.Errorf("recovery reused old PVC %s", name)
						}
					}
					if err := k.validateStableServices(ctx); err != nil {
						return RestoreState{}, err
					}
					return RestoreState{ClusterUID: uid, BackupUID: backup.UID, PVCUIDs: pvcs}, nil
				}
			}
		}
		if time.Now().After(deadline) {
			return RestoreState{}, fmt.Errorf("timed out waiting for ArgoCD self-healed three-instance recovery")
		}
		select {
		case <-ctx.Done():
			return RestoreState{}, ctx.Err()
		case <-time.After(k.pollInterval):
		}
	}
}

func (k *KubeOps) VerifyDirectContent(ctx context.Context, marker Marker, restore RestoreState) error {
	if restore.ClusterUID == "" || restore.ClusterUID == marker.SourceClusterUID {
		return fmt.Errorf("restore UID is missing or identical to source")
	}
	runSQL, _ := sqlLiteral(marker.RunID)
	raw, err := k.psql(ctx, "inari", "SELECT run_id,nonce,source_cluster_uid,extract(epoch from committed_at)::bigint FROM public.e2e_nightly_reset_markers WHERE run_id="+runSQL+";")
	if err != nil {
		return err
	}
	got, err := parseMarkerRow(raw, marker.RunID)
	if err != nil {
		return err
	}
	if got.Nonce != marker.Nonce || got.SourceClusterUID != marker.SourceClusterUID || !got.CommittedAt.Equal(marker.CommittedAt) {
		return fmt.Errorf("restored marker content does not match the pre-backup row")
	}
	realmRaw, err := k.psql(ctx, "keycloak", "SELECT count(*) FROM realm WHERE name='inari';")
	if err != nil {
		return err
	}
	if strings.TrimSpace(realmRaw) != "1" {
		return fmt.Errorf("expected exactly one restored Keycloak realm row, got %q", strings.TrimSpace(realmRaw))
	}
	// inari-server bootstraps an empty inari OpenFGA store on startup. Prove the
	// physical store row survived recovery before RecycleClients can recreate it.
	storeRaw, err := k.psql(ctx, "openfga", "SELECT count(*) FROM store WHERE name='inari';")
	if err != nil {
		return err
	}
	if strings.TrimSpace(storeRaw) != "1" {
		return fmt.Errorf("expected exactly one restored OpenFGA store row, got %q", strings.TrimSpace(storeRaw))
	}
	return nil
}

func (k *KubeOps) ValidateRecovered(ctx context.Context, state ResetState) error {
	application, err := k.get(ctx, "argocd", "application", "inari-e2e-platform-config")
	if err != nil {
		return err
	}
	if err := validatePlatformApplication(application); err != nil {
		return err
	}
	cluster, err := k.get(ctx, k.cfg.Namespace, "cluster", resetClusterName)
	if err != nil {
		return err
	}
	if stringAt(cluster, "metadata", "uid") != state.Restore.ClusterUID {
		return fmt.Errorf("live Cluster UID does not match DR-proven restore")
	}
	if err := validateRecoveryCreation(cluster); err != nil {
		return err
	}
	if err := validateHealthyCluster(cluster); err != nil {
		return err
	}
	annotations, _ := nested(cluster, "metadata", "annotations").(map[string]any)
	if annotations["cnpg.io/skipEmptyWalArchiveCheck"] != nil {
		return fmt.Errorf("unsafe WAL archive override is present")
	}
	backup, err := k.get(ctx, k.cfg.Namespace, "backup", resetBackupName)
	if err != nil {
		return err
	}
	if stringAt(backup, "metadata", "uid") != state.Backup.UID {
		return fmt.Errorf("live Backup UID does not match DR-proven identity")
	}
	return nil
}
