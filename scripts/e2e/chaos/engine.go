package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/template"
	"time"
)

//go:embed manifests
var manifestFS embed.FS

// CommandRunner is the small exec seam used by kubectl and Playwright fakes.
type CommandRunner interface {
	Run(ctx context.Context, dir string, env []string, input []byte, name string, args ...string) (string, error)
}

type ExecRunner struct{ Stdout io.Writer }

func (r ExecRunner) Run(ctx context.Context, dir string, env []string, input []byte, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	output, err := cmd.CombinedOutput()
	if r.Stdout != nil && len(output) > 0 {
		fmt.Fprintln(r.Stdout, strings.TrimSpace(string(output)))
	}
	if err != nil {
		return string(output), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return string(output), nil
}

type KubeClient struct {
	Binary    string
	Namespace string
	Runner    CommandRunner
}

func (k *KubeClient) Output(ctx context.Context, input []byte, args ...string) (string, error) {
	if k.Namespace != e2eNamespace {
		return "", fmt.Errorf("kubectl namespace guard: %q", k.Namespace)
	}
	binary := k.Binary
	if binary == "" {
		binary = "kubectl"
	}
	all := []string{"-n", k.Namespace}
	all = append(all, args...)
	return k.Runner.Run(ctx, "", nil, input, binary, all...)
}

func (k *KubeClient) ClusterOutput(ctx context.Context, args ...string) (string, error) {
	binary := k.Binary
	if binary == "" {
		binary = "kubectl"
	}
	return k.Runner.Run(ctx, "", nil, nil, binary, args...)
}

func (k *KubeClient) Apply(ctx context.Context, manifest []byte) error {
	_, err := k.Output(ctx, manifest, "apply", "-f", "-")
	return err
}

func (k *KubeClient) GetJSON(ctx context.Context, resource, name string) ([]byte, error) {
	out, err := k.Output(ctx, nil, "get", resource, name, "-o", "json")
	return []byte(out), err
}

func (k *KubeClient) Delete(ctx context.Context, resource, name string) error {
	_, err := k.Output(ctx, nil, "delete", resource, name, "--ignore-not-found", "--wait=true", "--timeout=45s")
	return err
}

func (k *KubeClient) NamesByLabel(ctx context.Context, resource, selector string) ([]string, error) {
	out, err := k.Output(ctx, nil, "get", resource, "-l", selector, "-o", "jsonpath={.items[*].metadata.name}")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

type engineDefinition struct {
	Key              string
	Fault            string
	DurationSeconds  int
	TargetContainer  string
	DestinationHosts string
	LatencyMS        int
	LossPercent      int
	Playwright       bool
}

const natsPodSelector = "app.kubernetes.io/name=nats,app.kubernetes.io/instance=nats,app.kubernetes.io/component=nats"

var engineRegistry = map[string]engineDefinition{
	"cnpg-primary-delete": {Key: "cnpg-primary-delete", Fault: "pod-delete", DurationSeconds: 120, TargetContainer: "postgres", Playwright: true},
	"keycloak-latency":    {Key: "keycloak-latency", Fault: "pod-network-latency", DurationSeconds: 120, TargetContainer: "server", DestinationHosts: "keycloak-service.inari-e2e.svc.cluster.local", LatencyMS: 250, Playwright: true},
	"nats-outage":         {Key: "nats-outage", Fault: "pod-network-loss", DurationSeconds: 120, TargetContainer: "nats", LossPercent: 100, Playwright: true},
	"openfga-latency":     {Key: "openfga-latency", Fault: "pod-network-latency", DurationSeconds: 120, TargetContainer: "server", DestinationHosts: "openfga.inari-e2e.svc.cluster.local", LatencyMS: 250, Playwright: true},
	"openfga-timeout":     {Key: "openfga-timeout", Fault: "pod-network-latency", DurationSeconds: 120, TargetContainer: "server", DestinationHosts: "openfga.inari-e2e.svc.cluster.local", LatencyMS: 90000},
	"server-pod-delete":   {Key: "server-pod-delete", Fault: "pod-delete", DurationSeconds: 1, TargetContainer: "server", Playwright: true},
	"negative-control":    {Key: "negative-control", Fault: "pod-network-loss", DurationSeconds: 120, TargetContainer: "server", LossPercent: 100, Playwright: true},
}

type TargetEvidence struct {
	Pod       string `json:"pod"`
	UID       string `json:"uid"`
	Node      string `json:"node"`
	Container string `json:"container"`
}

type Engine struct {
	Definition        engineDefinition
	Name              string
	ExperimentName    string
	ResultName        string
	TargetPods        []string
	Targets           []TargetEvidence
	Manifest          []byte
	Experiment        []byte
	ExperimentApplied bool
	Applied           bool
	RunningResult     []byte
	RawResult         []byte
}

type templateData struct {
	Name             string
	ExperimentName   string
	RunID            string
	TargetPods       string
	TargetContainer  string
	DestinationHosts string
	DurationSeconds  int
	LatencyMS        int
	LossPercent      int
	APIURL           string
	KeycloakURL      string
	OpenFGAHealthURL string
}

func renderEngine(cfg Config, key string, targets []string) (*Engine, error) {
	def, ok := engineRegistry[key]
	if !ok {
		return nil, fmt.Errorf("unknown engine %q", key)
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("engine %s has an empty target snapshot", key)
	}
	short := shortRunID(cfg.RunID)
	engine := &Engine{
		Definition:     def,
		Name:           "e2e-" + short + "-" + key,
		ExperimentName: def.Fault + "-" + short,
		TargetPods:     append([]string(nil), targets...),
	}
	engine.ResultName = engine.Name + "-" + engine.ExperimentName
	if len(engine.ResultName) > 63 {
		return nil, fmt.Errorf("generated ChaosResult name exceeds 63 characters: %s", engine.ResultName)
	}
	data := templateData{
		Name:             engine.Name,
		ExperimentName:   engine.ExperimentName,
		RunID:            cfg.RunID,
		TargetPods:       strings.Join(targets, ","),
		TargetContainer:  def.TargetContainer,
		DestinationHosts: def.DestinationHosts,
		DurationSeconds:  def.DurationSeconds,
		LatencyMS:        def.LatencyMS,
		LossPercent:      def.LossPercent,
		APIURL:           "https://" + cfg.BaseDomain + "/api/v1/tenants",
		KeycloakURL:      cfg.KCURL + "/realms/inari/.well-known/openid-configuration",
		OpenFGAHealthURL: "http://openfga.inari-e2e.svc.cluster.local:8080/healthz",
	}
	functions := template.FuncMap{"join": strings.Join}
	for _, item := range []struct {
		path   string
		output *[]byte
	}{
		{path: "manifests/engines/" + key + ".yaml", output: &engine.Manifest},
		{path: "manifests/experiments/" + def.Fault + ".yaml", output: &engine.Experiment},
	} {
		raw, err := manifestFS.ReadFile(item.path)
		if err != nil {
			return nil, err
		}
		tmpl, err := template.New(filepath.Base(item.path)).Funcs(functions).Option("missingkey=error").Parse(string(raw))
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", item.path, err)
		}
		var rendered bytes.Buffer
		if err := tmpl.Execute(&rendered, data); err != nil {
			return nil, fmt.Errorf("render %s: %w", item.path, err)
		}
		*item.output = rendered.Bytes()
	}
	for _, manifest := range [][]byte{engine.Manifest, engine.Experiment} {
		if err := validateManifestNamespace(manifest); err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
	}
	for _, pod := range targets {
		if !bytes.Contains(engine.Manifest, []byte(pod)) {
			return nil, fmt.Errorf("engine %s omitted snapshotted target %q", key, pod)
		}
	}
	return engine, nil
}

var namespaceLine = regexp.MustCompile(`(?m)^\s*(?:namespace|appns):\s*["']?([^\s#"']+)`)

func validateManifestNamespace(manifest []byte) error {
	matches := namespaceLine.FindAllSubmatch(manifest, -1)
	if len(matches) == 0 {
		return fmt.Errorf("rendered manifest has no explicit namespace")
	}
	for _, match := range matches {
		if string(match[1]) != e2eNamespace {
			return fmt.Errorf("forbidden namespace %q in rendered manifest", match[1])
		}
	}
	for _, forbidden := range []string{"kind: ClusterRole", "kind: ClusterRoleBinding", "inari-system", "inari.7kgroup.org", "auth.7kgroup.org"} {
		if bytes.Contains(manifest, []byte(forbidden)) {
			return fmt.Errorf("forbidden live/cluster-wide value %q in rendered manifest", forbidden)
		}
	}
	return nil
}

func (e *Engine) WriteManifests(evidenceDir string) error {
	for _, item := range []struct {
		dir  string
		name string
		raw  []byte
	}{
		{dir: "engines", name: e.Definition.Key + ".yaml", raw: e.Manifest},
		{dir: "experiments", name: e.Definition.Key + ".yaml", raw: e.Experiment},
	} {
		dir := filepath.Join(evidenceDir, item.dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, item.name), item.raw, 0o644); err != nil {
			return err
		}
	}
	return nil
}

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type VolumeMount struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
}

type Volume struct {
	Name     string `json:"name"`
	HostPath *struct {
		Path string `json:"path"`
	} `json:"hostPath"`
}

type Container struct {
	Name         string        `json:"name"`
	Image        string        `json:"image"`
	Env          []EnvVar      `json:"env"`
	VolumeMounts []VolumeMount `json:"volumeMounts"`
}

type ContainerState struct {
	Running *struct {
		StartedAt string `json:"startedAt"`
	} `json:"running"`
	Waiting *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"waiting"`
	Terminated *struct {
		Reason     string `json:"reason"`
		Message    string `json:"message"`
		ExitCode   int    `json:"exitCode"`
		StartedAt  string `json:"startedAt"`
		FinishedAt string `json:"finishedAt"`
	} `json:"terminated"`
}

type ContainerStatus struct {
	Name    string         `json:"name"`
	Image   string         `json:"image"`
	ImageID string         `json:"imageID"`
	State   ContainerState `json:"state"`
}

type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type Pod struct {
	Metadata struct {
		Name      string            `json:"name"`
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
		UID       string            `json:"uid"`
	} `json:"metadata"`
	Spec struct {
		NodeName   string      `json:"nodeName"`
		Containers []Container `json:"containers"`
		Volumes    []Volume    `json:"volumes"`
	} `json:"spec"`
	Status struct {
		Phase             string            `json:"phase"`
		Reason            string            `json:"reason"`
		Message           string            `json:"message"`
		Conditions        []Condition       `json:"conditions"`
		ContainerStatuses []ContainerStatus `json:"containerStatuses"`
	} `json:"status"`
}

type ContainerEvidence struct {
	Name       string `json:"name"`
	Image      string `json:"image"`
	ImageID    string `json:"imageID,omitempty"`
	State      string `json:"state"`
	Reason     string `json:"reason,omitempty"`
	Message    string `json:"message,omitempty"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
	ExitCode   *int   `json:"exitCode,omitempty"`
}

type HelperPodEvidence struct {
	Pod              string              `json:"pod"`
	UID              string              `json:"uid"`
	Node             string              `json:"node"`
	Phase            string              `json:"phase"`
	Reason           string              `json:"reason,omitempty"`
	Message          string              `json:"message,omitempty"`
	Conditions       []Condition         `json:"conditions,omitempty"`
	Targets          string              `json:"targets"`
	ContainerRuntime string              `json:"containerRuntime"`
	SocketPath       string              `json:"socketPath"`
	SocketHostPath   string              `json:"socketHostPath"`
	Containers       []ContainerEvidence `json:"containers"`
}

func (p Pod) Ready() bool {
	if p.Status.Phase != "Running" {
		return false
	}
	for _, condition := range p.Status.Conditions {
		if condition.Type == "Ready" {
			return condition.Status == "True"
		}
	}
	return false
}

func (p Pod) HasContainer(name string) bool {
	for _, container := range p.Spec.Containers {
		if container.Name == name {
			return true
		}
	}
	return false
}

func listPods(ctx context.Context, kube *KubeClient, selector string) ([]Pod, error) {
	out, err := kube.Output(ctx, nil, "get", "pods", "-l", selector, "-o", "json")
	if err != nil {
		return nil, err
	}
	var list struct {
		Items []Pod `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, err
	}
	for _, pod := range list.Items {
		if pod.Metadata.Namespace != e2eNamespace {
			return nil, fmt.Errorf("target pod %s escaped into namespace %q", pod.Metadata.Name, pod.Metadata.Namespace)
		}
	}
	return list.Items, nil
}

func collectHelperEvidence(raw []byte) ([]HelperPodEvidence, error) {
	var list struct {
		Items []Pod `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode helper pod list: %w", err)
	}
	var helpers []HelperPodEvidence
	for _, pod := range list.Items {
		env := map[string]string{}
		for _, container := range pod.Spec.Containers {
			for _, variable := range container.Env {
				switch variable.Name {
				case "TARGETS", "CONTAINER_RUNTIME", "SOCKET_PATH":
					env[variable.Name] = variable.Value
				}
			}
		}
		if !strings.Contains(pod.Metadata.Labels["app"], "-helper-") && env["TARGETS"] == "" {
			continue
		}
		helper := HelperPodEvidence{
			Pod:              pod.Metadata.Name,
			UID:              pod.Metadata.UID,
			Node:             pod.Spec.NodeName,
			Phase:            pod.Status.Phase,
			Reason:           pod.Status.Reason,
			Message:          pod.Status.Message,
			Conditions:       append([]Condition(nil), pod.Status.Conditions...),
			Targets:          env["TARGETS"],
			ContainerRuntime: env["CONTAINER_RUNTIME"],
			SocketPath:       env["SOCKET_PATH"],
		}
		volumeNames := map[string]bool{}
		for _, container := range pod.Spec.Containers {
			for _, mount := range container.VolumeMounts {
				if mount.MountPath == helper.SocketPath {
					volumeNames[mount.Name] = true
				}
			}
		}
		for _, volume := range pod.Spec.Volumes {
			if volumeNames[volume.Name] && volume.HostPath != nil {
				helper.SocketHostPath = volume.HostPath.Path
				break
			}
		}
		for _, container := range pod.Spec.Containers {
			evidence := ContainerEvidence{Name: container.Name, Image: container.Image, State: "unknown"}
			for _, status := range pod.Status.ContainerStatuses {
				if status.Name != container.Name {
					continue
				}
				evidence.ImageID = status.ImageID
				switch {
				case status.State.Running != nil:
					evidence.State = "running"
					evidence.StartedAt = status.State.Running.StartedAt
				case status.State.Waiting != nil:
					evidence.State = "waiting"
					evidence.Reason = status.State.Waiting.Reason
					evidence.Message = status.State.Waiting.Message
				case status.State.Terminated != nil:
					evidence.State = "terminated"
					evidence.Reason = status.State.Terminated.Reason
					evidence.Message = status.State.Terminated.Message
					evidence.StartedAt = status.State.Terminated.StartedAt
					evidence.FinishedAt = status.State.Terminated.FinishedAt
					exitCode := status.State.Terminated.ExitCode
					evidence.ExitCode = &exitCode
				}
				break
			}
			helper.Containers = append(helper.Containers, evidence)
		}
		helpers = append(helpers, helper)
	}
	sort.Slice(helpers, func(i, j int) bool { return helpers[i].Pod < helpers[j].Pod })
	return helpers, nil
}

func helperHasTarget(helper HelperPodEvidence, target TargetEvidence) bool {
	want := target.Pod + ":" + e2eNamespace + ":" + target.Container
	for _, raw := range strings.Split(helper.Targets, ";") {
		targetSpec := strings.TrimSpace(raw)
		if targetSpec == want || strings.HasPrefix(targetSpec, want+":") {
			return true
		}
	}
	return false
}

func validateHelperCoverage(helpers []HelperPodEvidence, targets []TargetEvidence) error {
	var errs []error
	for _, target := range targets {
		matched := false
		for _, helper := range helpers {
			if helper.Node != target.Node || !helperHasTarget(helper, target) {
				continue
			}
			matched = true
			if helper.Pod == "" || helper.UID == "" {
				errs = append(errs, fmt.Errorf("helper for target %s@%s lacks pod name or UID", target.Pod, target.Node))
			}
			if helper.Phase == "" {
				errs = append(errs, fmt.Errorf("helper %s for target %s lacks phase evidence", helper.Pod, target.Pod))
			}
			if helper.ContainerRuntime == "" {
				errs = append(errs, fmt.Errorf("helper %s for target %s lacks container runtime", helper.Pod, target.Pod))
			}
			if helper.SocketPath == "" || helper.SocketHostPath == "" {
				errs = append(errs, fmt.Errorf("helper %s for target %s lacks socket evidence", helper.Pod, target.Pod))
			} else if helper.SocketPath != helper.SocketHostPath {
				errs = append(errs, fmt.Errorf("helper %s socket mount %q does not match selected socket %q", helper.Pod, helper.SocketHostPath, helper.SocketPath))
			}
			if len(helper.Containers) == 0 {
				errs = append(errs, fmt.Errorf("helper %s for target %s has no container evidence", helper.Pod, target.Pod))
			}
			for _, container := range helper.Containers {
				if container.Image == "" {
					errs = append(errs, fmt.Errorf("helper %s container %s lacks image evidence", helper.Pod, container.Name))
				}
				switch container.State {
				case "running", "terminated":
					if container.ImageID == "" {
						errs = append(errs, fmt.Errorf("helper %s %s container %s lacks imageID evidence", helper.Pod, container.State, container.Name))
					}
				case "waiting":
					if container.Reason == "" {
						errs = append(errs, fmt.Errorf("helper %s container %s lacks waiting reason evidence", helper.Pod, container.Name))
					}
				}
			}
		}
		if !matched {
			errs = append(errs, fmt.Errorf("target %s@%s has no mapped helper", target.Pod, target.Node))
		}
	}
	return errors.Join(errs...)
}

func newTargetEvidence(pod Pod, container string) (TargetEvidence, error) {
	target := TargetEvidence{Pod: pod.Metadata.Name, UID: pod.Metadata.UID, Node: pod.Spec.NodeName, Container: container}
	if target.Pod == "" {
		return TargetEvidence{}, fmt.Errorf("target pod name is empty")
	}
	if target.UID == "" {
		return TargetEvidence{}, fmt.Errorf("target pod %s has no UID", target.Pod)
	}
	if target.Node == "" {
		return TargetEvidence{}, fmt.Errorf("target pod %s has no node", target.Pod)
	}
	return target, nil
}

func readyTargetEvidence(pods []Pod, container string) ([]TargetEvidence, error) {
	var targets []TargetEvidence
	seenPods := map[string]bool{}
	seenUIDs := map[string]bool{}
	for _, pod := range pods {
		if !pod.Ready() {
			continue
		}
		if !pod.HasContainer(container) {
			return nil, fmt.Errorf("target pod %s has no %q container", pod.Metadata.Name, container)
		}
		target, err := newTargetEvidence(pod, container)
		if err != nil {
			return nil, err
		}
		if seenPods[target.Pod] {
			return nil, fmt.Errorf("duplicate target pod %q", target.Pod)
		}
		if seenUIDs[target.UID] {
			return nil, fmt.Errorf("duplicate target UID %q", target.UID)
		}
		seenPods[target.Pod] = true
		seenUIDs[target.UID] = true
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].Pod < targets[j].Pod })
	return targets, nil
}

func targetNames(targets []TargetEvidence) []string {
	names := make([]string, 0, len(targets))
	for _, target := range targets {
		names = append(names, target.Pod)
	}
	sort.Strings(names)
	return names
}

func reconcileTargetSnapshot(pods []Pod, expected []TargetEvidence) error {
	if len(pods) != len(expected) {
		return fmt.Errorf("recovered target count=%d, want %d", len(pods), len(expected))
	}
	current := make(map[string]Pod, len(pods))
	for _, pod := range pods {
		if _, exists := current[pod.Metadata.Name]; exists {
			return fmt.Errorf("duplicate recovered target pod %q", pod.Metadata.Name)
		}
		current[pod.Metadata.Name] = pod
	}
	var errs []error
	for _, target := range expected {
		pod, exists := current[target.Pod]
		if !exists {
			errs = append(errs, fmt.Errorf("recovered target %s is missing", target.Pod))
			continue
		}
		if pod.Metadata.UID != target.UID {
			errs = append(errs, fmt.Errorf("recovered target %s UID=%q, want original UID %q", target.Pod, pod.Metadata.UID, target.UID))
		}
		if pod.Spec.NodeName != target.Node {
			errs = append(errs, fmt.Errorf("recovered target %s node=%q, want %q", target.Pod, pod.Spec.NodeName, target.Node))
		}
		if !pod.Ready() {
			errs = append(errs, fmt.Errorf("recovered target %s is not Ready", target.Pod))
		}
		if !pod.HasContainer(target.Container) {
			errs = append(errs, fmt.Errorf("recovered target %s has no %q container", target.Pod, target.Container))
		}
	}
	return errors.Join(errs...)
}

func validateTargetCoverage(key string, targets []TargetEvidence) error {
	if key != "nats-outage" {
		return nil
	}
	wantWorkers := []string{"k8s-worker-1", "k8s-worker-2", "k8s-worker-3"}
	if len(targets) != len(wantWorkers) {
		return fmt.Errorf("NATS target coverage has %d targets across workers, want exactly 3 on %s", len(targets), strings.Join(wantWorkers, ","))
	}
	seenPods := map[string]bool{}
	seenUIDs := map[string]bool{}
	seenWorkers := map[string]bool{}
	for _, target := range targets {
		if seenPods[target.Pod] {
			return fmt.Errorf("duplicate target pod %q", target.Pod)
		}
		if seenUIDs[target.UID] {
			return fmt.Errorf("duplicate target UID %q", target.UID)
		}
		if seenWorkers[target.Node] {
			return fmt.Errorf("duplicate worker %q in NATS target coverage", target.Node)
		}
		seenPods[target.Pod] = true
		seenUIDs[target.UID] = true
		seenWorkers[target.Node] = true
	}
	for _, worker := range wantWorkers {
		if !seenWorkers[worker] {
			return fmt.Errorf("NATS target coverage workers missing %q", worker)
		}
	}
	return nil
}

func resolveTargetSnapshot(ctx context.Context, cfg Config, kube *KubeClient, key string) ([]TargetEvidence, error) {
	def := engineRegistry[key]
	if key == "cnpg-primary-delete" {
		raw, err := kube.GetJSON(ctx, "cluster.postgresql.cnpg.io", "postgresql")
		if err != nil {
			return nil, err
		}
		var cluster struct {
			Status struct {
				CurrentPrimary string `json:"currentPrimary"`
			} `json:"status"`
		}
		if err := json.Unmarshal(raw, &cluster); err != nil {
			return nil, err
		}
		if cluster.Status.CurrentPrimary == "" {
			return nil, fmt.Errorf("CNPG currentPrimary is empty")
		}
		pods, err := listPods(ctx, kube, "cnpg.io/cluster=postgresql")
		if err != nil {
			return nil, err
		}
		for _, pod := range pods {
			if pod.Metadata.Name == cluster.Status.CurrentPrimary {
				if !pod.Ready() || !pod.HasContainer("postgres") {
					return nil, fmt.Errorf("CNPG primary %s is not a Ready postgres pod", pod.Metadata.Name)
				}
				target, err := newTargetEvidence(pod, "postgres")
				if err != nil {
					return nil, err
				}
				return []TargetEvidence{target}, nil
			}
		}
		return nil, fmt.Errorf("CNPG primary %s is absent from the e2e pod snapshot", cluster.Status.CurrentPrimary)
	}
	if key == "nats-outage" {
		pods, err := listPods(ctx, kube, natsPodSelector)
		if err != nil {
			return nil, err
		}
		targets, err := readyTargetEvidence(pods, def.TargetContainer)
		if err != nil {
			return nil, err
		}
		if err := validateTargetCoverage(key, targets); err != nil {
			return nil, err
		}
		return targets, nil
	}
	pods, err := listPods(ctx, kube, "app.kubernetes.io/name=inari-server,app.kubernetes.io/instance=inari-server,app.kubernetes.io/component=inari-server")
	if err != nil {
		return nil, err
	}
	targets, err := readyTargetEvidence(pods, def.TargetContainer)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("no Ready inari-server targets")
	}
	switch key {
	case "server-pod-delete":
		if len(targets) != 2 {
			return nil, fmt.Errorf("server replacement requires exactly 2 Ready replicas, got %d", len(targets))
		}
		return targets[:1], nil
	case "negative-control":
		if len(targets) != 2 {
			return nil, fmt.Errorf("negative control requires exactly 2 Ready replicas, got %d", len(targets))
		}
	}
	return targets, nil
}

func preflight(ctx context.Context, kube *KubeClient) error {
	out, err := kube.ClusterOutput(ctx, "api-resources", "--api-group=litmuschaos.io", "-o", "name")
	if err != nil {
		return fmt.Errorf("Litmus API discovery: %w", err)
	}
	for _, resource := range []string{"chaosengines", "chaosexperiments", "chaosresults"} {
		found := false
		for _, line := range strings.Fields(out) {
			if line == resource || strings.HasPrefix(line, resource+".") {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("Litmus resource %s is not served", resource)
		}
	}
	raw, err := kube.GetJSON(ctx, "deployment", "litmus")
	if err != nil {
		return fmt.Errorf("Litmus operator: %w", err)
	}
	var deployment struct {
		Status struct {
			ReadyReplicas int `json:"readyReplicas"`
		} `json:"status"`
	}
	if err := json.Unmarshal(raw, &deployment); err != nil {
		return err
	}
	if deployment.Status.ReadyReplicas != 1 {
		return fmt.Errorf("Litmus operator readyReplicas=%d, want 1", deployment.Status.ReadyReplicas)
	}
	return nil
}

func ensureNoStaleResources(ctx context.Context, kube *KubeClient, runID string) error {
	for _, resource := range []string{"chaosengines", "chaosresults"} {
		names, err := kube.NamesByLabel(ctx, resource, "e2e.inari.io/run-id="+runID)
		if err != nil {
			return err
		}
		if len(names) != 0 {
			return fmt.Errorf("stale %s for run %s: %s", resource, runID, strings.Join(names, ","))
		}
	}
	return nil
}

func waitForResult(ctx context.Context, kube *KubeClient, engine *Engine, terminal bool) ([]byte, error) {
	deadline := time.Now().Add(6 * time.Minute)
	var last []byte
	var lastErr error
	for time.Now().Before(deadline) {
		raw, err := kube.GetJSON(ctx, "chaosresult", engine.ResultName)
		if err == nil {
			last = raw
			result, parseErr := parseChaosResult(raw, engine.ResultName)
			if parseErr != nil {
				lastErr = parseErr
			} else if terminal && result.Terminal() {
				return raw, nil
			} else if !terminal && result.Terminal() {
				return raw, fmt.Errorf("ChaosResult reached terminal phase=%q verdict=%q before the injection gate was satisfied", result.Phase(), result.Verdict())
			} else if !terminal && result.Running() {
				// Retain the latest partial injection snapshot if a later poll
				// reaches a terminal error before every target is injected.
				engine.RunningResult = append(engine.RunningResult[:0], raw...)
				if duringReady(result, engine) {
					return raw, nil
				}
			}
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if lastErr != nil {
		return last, fmt.Errorf("waiting for ChaosResult %s: %w", engine.ResultName, lastErr)
	}
	return last, fmt.Errorf("waiting for ChaosResult %s: deadline exceeded", engine.ResultName)
}

func collectRecordedResources(raw []byte) (pods, jobs []string) {
	var engine struct {
		Status struct {
			Experiments []struct {
				RunnerPod     string `json:"runnerPod"`
				ExperimentPod string `json:"experimentPod"`
				JobName       string `json:"jobName"`
			} `json:"experiments"`
		} `json:"status"`
	}
	if json.Unmarshal(raw, &engine) != nil {
		return nil, nil
	}
	for _, experiment := range engine.Status.Experiments {
		for _, pod := range []string{experiment.RunnerPod, experiment.ExperimentPod} {
			if pod != "" {
				pods = append(pods, pod)
			}
		}
		if experiment.JobName != "" {
			jobs = append(jobs, experiment.JobName)
		}
	}
	return pods, jobs
}

// CleanupEngine uses only the exact run-scoped object names and resources
// recorded in engine status. It never deletes by a broad application label.
func CleanupEngine(ctx context.Context, kube *KubeClient, engine *Engine) error {
	if !engine.Applied && !engine.ExperimentApplied {
		return nil
	}
	var errs []string
	raw, err := kube.GetJSON(ctx, "chaosengine", engine.Name)
	if err != nil {
		raw = engine.Manifest
	}
	pods, jobs := collectRecordedResources(raw)
	_, _ = kube.Output(ctx, nil, "patch", "chaosengine", engine.Name, "--type=merge", "-p", `{"spec":{"engineState":"stop"}}`)
	for _, item := range []struct{ resource, name string }{{"chaosengine", engine.Name}, {"chaosresult", engine.ResultName}, {"chaosexperiment", engine.ExperimentName}} {
		if err := kube.Delete(ctx, item.resource, item.name); err != nil {
			errs = append(errs, fmt.Sprintf("delete %s/%s: %v", item.resource, item.name, err))
		}
	}
	for _, pod := range pods {
		if err := kube.Delete(ctx, "pod", pod); err != nil {
			errs = append(errs, fmt.Sprintf("delete recorded pod/%s: %v", pod, err))
		}
	}
	for _, job := range jobs {
		if err := kube.Delete(ctx, "job", job); err != nil {
			errs = append(errs, fmt.Sprintf("delete recorded job/%s: %v", job, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func leftoverResources(ctx context.Context, kube *KubeClient, engine *Engine, runID string) error {
	var leftovers []string
	for _, resource := range []string{"chaosengines", "chaosresults", "chaosexperiments", "pods", "jobs"} {
		for _, selector := range []string{"e2e.inari.io/run-id=" + runID, "chaosEngineName=" + engine.Name} {
			names, err := kube.NamesByLabel(ctx, resource, selector)
			if err != nil {
				return err
			}
			for _, name := range names {
				leftovers = append(leftovers, resource+"/"+name)
			}
		}
	}
	if len(leftovers) > 0 {
		sort.Strings(leftovers)
		return fmt.Errorf("leftover chaos resources: %s", strings.Join(leftovers, ", "))
	}
	return nil
}
