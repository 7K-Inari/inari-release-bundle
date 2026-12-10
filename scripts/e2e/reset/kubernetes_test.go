package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

type recordedCommand struct {
	stdin string
	name  string
	args  []string
}

type stubRunner struct {
	calls     []recordedCommand
	stdout    string
	stderr    string
	err       error
	responses map[string]string
	handler   func(stdin, name string, args []string) (string, string, error)
}

func (r *stubRunner) Run(_ context.Context, stdin, name string, args ...string) (string, string, error) {
	r.calls = append(r.calls, recordedCommand{stdin: stdin, name: name, args: append([]string(nil), args...)})
	if r.handler != nil {
		return r.handler(stdin, name, args)
	}
	if r.responses != nil {
		for needle, output := range r.responses {
			if strings.Contains(strings.Join(args, " "), needle) {
				return output, "", nil
			}
		}
	}
	return r.stdout, r.stderr, r.err
}

func requireRawUIDDelete(t *testing.T, calls []recordedCommand, apiPath, uid string) {
	t.Helper()
	for _, call := range calls {
		joined := strings.Join(call.args, " ")
		if strings.Contains(joined, "delete") && strings.Contains(joined, "--raw") && strings.Contains(joined, apiPath) {
			if !strings.Contains(call.stdin, `"uid":"`+uid+`"`) {
				t.Fatalf("raw delete %s lacks UID precondition: %s", apiPath, call.stdin)
			}
			return
		}
	}
	t.Fatalf("missing UID-preconditioned raw delete for %s: %+v", apiPath, calls)
}

func TestDeleteWithUIDRejectsMissingIdentityBeforeKubernetesCall(t *testing.T) {
	cfg := testConfig(t)
	runner := &stubRunner{}
	ops := NewKubeOps(cfg, runner)
	if err := ops.deleteWithUID(context.Background(), "/api/v1/namespaces/inari-e2e/persistentvolumeclaims/postgresql-1", ""); err == nil {
		t.Fatal("missing UID authorized deletion")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("missing UID reached Kubernetes: %+v", runner.calls)
	}
}

func TestSetPluginsIsPartialSSAOnly(t *testing.T) {
	cfg := testConfig(t)
	runner := &stubRunner{}
	ops := NewKubeOps(cfg, runner)
	if err := ops.SetPlugins(context.Background(), []BarmanPlugin{{Name: barmanPluginName, IsWALArchiver: true, BarmanObjectName: resetObjectStore, ServerName: "postgresql-new"}}); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls=%d", len(runner.calls))
	}
	call := runner.calls[0]
	joined := strings.Join(call.args, " ")
	for _, required := range []string{"--server-side", "--field-manager=e2e-nightly-reset", "--force-conflicts"} {
		if !strings.Contains(joined, required) {
			t.Errorf("apply missing %q: %s", required, joined)
		}
	}
	for _, forbidden := range []string{"bootstrap", "initdb", "recovery", "selfHeal", "application"} {
		if strings.Contains(call.stdin, forbidden) {
			t.Errorf("plugin SSA contains forbidden field %q:\n%s", forbidden, call.stdin)
		}
	}
	if !strings.Contains(call.stdin, `serverName: "postgresql-new"`) {
		t.Fatalf("new serverName missing:\n%s", call.stdin)
	}
}

func TestSetPluginsQuotesServerNameAsOneYAMLScalar(t *testing.T) {
	cfg := testConfig(t)
	runner := &stubRunner{}
	ops := NewKubeOps(cfg, runner)
	serverName := "postgresql:old\ninitdb: true"
	if err := ops.SetPlugins(context.Background(), []BarmanPlugin{{Name: barmanPluginName, IsWALArchiver: true, BarmanObjectName: resetObjectStore, ServerName: serverName}}); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 || !strings.Contains(runner.calls[0].stdin, "serverName: "+strconv.Quote(serverName)) {
		t.Fatalf("serverName was not encoded as one YAML scalar: %+v", runner.calls)
	}
}

func TestValidateRecoveryCreationRejectsUnsafeRender(t *testing.T) {
	valid := map[string]any{
		"spec": map[string]any{
			"instances": float64(3),
			"bootstrap": map[string]any{"recovery": map[string]any{"backup": map[string]any{"name": resetBackupName}}},
		},
	}
	if err := validateRecoveryCreation(valid); err != nil {
		t.Fatalf("valid recovery rejected: %v", err)
	}
	cases := map[string]func(map[string]any){
		"initdb": func(object map[string]any) {
			object["spec"].(map[string]any)["bootstrap"].(map[string]any)["initdb"] = map[string]any{}
		},
		"targetImmediate": func(object map[string]any) {
			object["spec"].(map[string]any)["bootstrap"].(map[string]any)["recovery"].(map[string]any)["recoveryTarget"] = map[string]any{"targetImmediate": true}
		},
		"wrong instances": func(object map[string]any) {
			object["spec"].(map[string]any)["instances"] = float64(1)
		},
		"plugins": func(object map[string]any) {
			object["spec"].(map[string]any)["plugins"] = []any{map[string]any{
				"name": barmanPluginName, "isWALArchiver": true,
				"parameters": map[string]any{"barmanObjectName": resetObjectStore, "serverName": "postgresql"},
			}}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(valid)
			var object map[string]any
			_ = json.Unmarshal(raw, &object)
			mutate(object)
			if err := validateRecoveryCreation(object); err == nil {
				t.Fatal("unsafe recovery accepted")
			}
		})
	}
}

func TestValidatePlatformApplicationRequiresSelfHealAndSyncedGit(t *testing.T) {
	valid := map[string]any{
		"spec":   map[string]any{"syncPolicy": map[string]any{"automated": map[string]any{"selfHeal": true}}},
		"status": map[string]any{"sync": map[string]any{"status": "Synced"}},
	}
	if err := validatePlatformApplication(valid); err != nil {
		t.Fatalf("valid Application rejected: %v", err)
	}
	for name, status := range map[string]string{"OutOfSync": "OutOfSync", "missing": ""} {
		t.Run(name, func(t *testing.T) {
			raw, _ := json.Marshal(valid)
			var object map[string]any
			_ = json.Unmarshal(raw, &object)
			object["status"].(map[string]any)["sync"].(map[string]any)["status"] = status
			if err := validatePlatformApplication(object); err == nil {
				t.Fatal("unsynced Git state accepted")
			}
		})
	}
}

func TestValidateSourceRejectsUnhealthyClusterBeforeFurtherReads(t *testing.T) {
	cfg := testConfig(t)
	runner := &stubRunner{responses: map[string]string{
		"get application inari-e2e-platform-config": `{"spec":{"syncPolicy":{"automated":{"selfHeal":true}}},"status":{"sync":{"status":"Synced"}}}`,
		"get cluster postgresql":                    `{"spec":{"instances":3},"status":{"instances":3,"readyInstances":2,"phase":"Cluster in healthy state"}}`,
	}}
	ops := NewKubeOps(cfg, runner)
	_, err := ops.ValidateSource(context.Background())
	if err == nil || !strings.Contains(err.Error(), "three healthy instances") {
		t.Fatalf("unhealthy source accepted: %v", err)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("validation continued after unhealthy source: %+v", runner.calls)
	}
}

func TestDeleteSourceRechecksSelfHealBeforeAnyDelete(t *testing.T) {
	cfg := testConfig(t)
	runner := &stubRunner{responses: map[string]string{
		"get application inari-e2e-platform-config": `{"spec":{"syncPolicy":{"automated":{"selfHeal":false}}}}`,
	}}
	ops := NewKubeOps(cfg, runner)
	deleted, err := ops.DeleteSource(context.Background(), SourceState{ClusterUID: "source"})
	if err == nil || deleted {
		t.Fatalf("selfHeal drift was not rejected fail-closed: deleted=%t err=%v", deleted, err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("unexpected operations after selfHeal drift: %+v", runner.calls)
	}
}

func TestDeleteSourceRejectsOutOfSyncGitBeforeAnyDelete(t *testing.T) {
	cfg := testConfig(t)
	runner := &stubRunner{responses: map[string]string{
		"get application inari-e2e-platform-config": `{"spec":{"syncPolicy":{"automated":{"selfHeal":true}}},"status":{"sync":{"status":"OutOfSync"}}}`,
	}}
	ops := NewKubeOps(cfg, runner)
	deleted, err := ops.DeleteSource(context.Background(), SourceState{ClusterUID: "source"})
	if err == nil || deleted {
		t.Fatalf("OutOfSync Git was not rejected fail-closed: deleted=%t err=%v", deleted, err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("unexpected operations after OutOfSync guard: %+v", runner.calls)
	}
}

func TestDeleteSourceRechecksSourceUIDAndConsent(t *testing.T) {
	for _, tc := range []struct {
		name       string
		clusterUID string
		consent    bool
	}{
		{name: "changed source UID", clusterUID: "replacement-uid", consent: true},
		{name: "missing consent", clusterUID: "source-uid", consent: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(t)
			consent := `"e2e.inari.io/allow-nightly-reset":"true"`
			if !tc.consent {
				consent = `"unrelated":"annotation"`
			}
			cluster := `{"metadata":{"uid":"` + tc.clusterUID + `","annotations":{` + consent + `}},"spec":{"bootstrap":{"recovery":{"backup":{"name":"e2e-nightly-reset-current"}}}}}`
			runner := &stubRunner{responses: map[string]string{
				"get application inari-e2e-platform-config": `{"spec":{"syncPolicy":{"automated":{"selfHeal":true}}},"status":{"sync":{"status":"Synced"}}}`,
				"get backup e2e-nightly-reset-current":      `{"metadata":{"uid":"backup-uid","labels":{"e2e.inari.io/reset-run":"run"}},"status":{"phase":"completed","backupId":"backup-id","serverName":"postgresql"}}`,
				"get cluster postgresql":                    cluster,
			}}
			ops := NewKubeOps(cfg, runner)
			ops.currentBackup = BackupInfo{UID: "backup-uid", BackupID: "backup-id", RunID: "run", ServerName: "postgresql"}
			deleted, err := ops.DeleteSource(context.Background(), SourceState{ClusterUID: "source-uid"})
			if err == nil || deleted {
				t.Fatalf("unsafe source change was accepted: deleted=%t err=%v", deleted, err)
			}
			for _, call := range runner.calls {
				if strings.Contains(strings.Join(call.args, " "), "delete") {
					t.Fatalf("unsafe source change reached deletion: %+v", runner.calls)
				}
			}
		})
	}
}

func TestDeleteSourceStopsWaitingWhenCanceled(t *testing.T) {
	cfg := testConfig(t)
	backup, _, _ := validBackupFixture()
	backupObject := map[string]any{
		"metadata": map[string]any{"name": resetBackupName, "uid": backup.UID, "labels": map[string]any{"e2e.inari.io/reset-run": backup.RunID}},
		"spec":     map[string]any{"method": "plugin", "target": "primary", "cluster": map[string]any{"name": "postgresql"}},
		"status": map[string]any{
			"phase": "completed", "backupId": backup.BackupID, "serverName": backup.ServerName,
			"startedAt": backup.StartedAt.Format(time.RFC3339), "stoppedAt": backup.StoppedAt.Format(time.RFC3339),
		},
	}
	backupJSON, _ := json.Marshal(backupObject)
	runner := &stubRunner{responses: map[string]string{
		"get application inari-e2e-platform-config": `{"spec":{"syncPolicy":{"automated":{"selfHeal":true}}},"status":{"sync":{"status":"Synced"}}}`,
		"get backup e2e-nightly-reset-current":      string(backupJSON),
		"get cluster postgresql":                    `{"metadata":{"uid":"source","annotations":{"e2e.inari.io/allow-nightly-reset":"true"}},"spec":{"bootstrap":{"recovery":{"backup":{"name":"e2e-nightly-reset-current"}}}}}`,
	}}
	ops := NewKubeOps(cfg, runner)
	ops.currentBackup = backup
	ops.pollInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	deleted, err := ops.DeleteSource(ctx, SourceState{ClusterUID: "source"})
	if !deleted || !errors.Is(err, context.Canceled) {
		t.Fatalf("deletion wait did not preserve quarantine and stop on cancellation: deleted=%t err=%v", deleted, err)
	}
}

func TestDeletePreflightRechecksBackupIdentity(t *testing.T) {
	cfg := testConfig(t)
	backup, _, _ := validBackupFixture()
	object := map[string]any{
		"metadata": map[string]any{"name": resetBackupName, "uid": "different", "labels": map[string]any{"e2e.inari.io/reset-run": backup.RunID}},
		"spec":     map[string]any{"method": "plugin", "target": "primary", "cluster": map[string]any{"name": "postgresql"}},
		"status":   map[string]any{"phase": "completed", "backupId": backup.BackupID, "serverName": backup.ServerName, "startedAt": backup.StartedAt.Format("2006-01-02T15:04:05Z07:00"), "stoppedAt": backup.StoppedAt.Format("2006-01-02T15:04:05Z07:00")},
	}
	raw, _ := json.Marshal(object)
	runner := &stubRunner{responses: map[string]string{"get backup e2e-nightly-reset-current": string(raw)}}
	ops := NewKubeOps(cfg, runner)
	if err := ops.validateCurrentBackup(context.Background(), backup); err == nil {
		t.Fatal("changed Backup UID accepted immediately before deletion")
	}
}

func TestExternalSecretMustBeReady(t *testing.T) {
	if externalSecretReady(map[string]any{}) {
		t.Fatal("missing ExternalSecret status accepted")
	}
	ready := map[string]any{"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}}
	if !externalSecretReady(ready) {
		t.Fatal("ready ExternalSecret rejected")
	}
}

func TestParseMarkerRowRejectsWrongIdentity(t *testing.T) {
	if _, err := parseMarkerRow("run|nonce|source|1780000000", "other"); err == nil {
		t.Fatal("wrong run accepted")
	}
	if _, err := parseMarkerRow("not-a-row", "run"); err == nil {
		t.Fatal("malformed marker accepted")
	}
}

func TestVerifyDirectContentRejectsMarkerMismatchBeforeOtherAssertions(t *testing.T) {
	cfg := testConfig(t)
	_, marker, _ := validBackupFixture()
	wrongMarker := strings.Join([]string{marker.RunID, "wrong-nonce", marker.SourceClusterUID, strconv.FormatInt(marker.CommittedAt.Unix(), 10)}, "|") + "\n"
	runner := &stubRunner{responses: map[string]string{
		"get pods":                  `{"items":[{"metadata":{"name":"postgresql-1","labels":{"cnpg.io/cluster":"postgresql","cnpg.io/instanceRole":"primary"}}}]}`,
		"e2e_nightly_reset_markers": wrongMarker,
	}}
	ops := NewKubeOps(cfg, runner)
	err := ops.VerifyDirectContent(context.Background(), marker, RestoreState{ClusterUID: "restored-uid", BackupUID: "backup-uid"})
	if err == nil || !strings.Contains(err.Error(), "restored marker content") {
		t.Fatalf("marker mismatch was accepted: %v", err)
	}
	for _, call := range runner.calls {
		joined := strings.Join(call.args, " ")
		if strings.Contains(joined, "FROM realm") || strings.Contains(joined, "FROM store") {
			t.Fatalf("marker mismatch did not stop remaining assertions: %+v", runner.calls)
		}
	}
}

func TestVerifyDirectContentRequiresRestoredOpenFGAStore(t *testing.T) {
	_, marker, _ := validBackupFixture()
	markerRow := strings.Join([]string{marker.RunID, marker.Nonce, marker.SourceClusterUID, strconv.FormatInt(marker.CommittedAt.Unix(), 10)}, "|") + "\n"
	for _, tc := range []struct {
		name       string
		storeCount string
		wantError  bool
	}{
		{name: "restored store", storeCount: "1\n"},
		{name: "missing store", storeCount: "0\n", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(t)
			runner := &stubRunner{responses: map[string]string{
				"get pods":                   `{"items":[{"metadata":{"name":"postgresql-1","labels":{"cnpg.io/cluster":"postgresql","cnpg.io/instanceRole":"primary"}}}]}`,
				"e2e_nightly_reset_markers":  markerRow,
				"SELECT count(*) FROM realm": "1\n",
				"SELECT count(*) FROM store": tc.storeCount,
			}}
			ops := NewKubeOps(cfg, runner)
			err := ops.VerifyDirectContent(context.Background(), marker, RestoreState{ClusterUID: "restored-uid", BackupUID: "backup-uid"})
			if tc.wantError && (err == nil || !strings.Contains(err.Error(), "OpenFGA store")) {
				t.Fatalf("missing physical OpenFGA store row accepted: %v", err)
			}
			if !tc.wantError && err != nil {
				t.Fatalf("valid restored content rejected: %v", err)
			}
		})
	}
}

func TestDeleteSourceUsesUIDPreconditionsForClusterAndPVC(t *testing.T) {
	cfg := testConfig(t)
	application := `{"spec":{"syncPolicy":{"automated":{"selfHeal":true}}},"status":{"sync":{"status":"Synced"}}}`
	currentBackup := `{"metadata":{"uid":"backup-uid","labels":{"e2e.inari.io/reset-run":"run"}},"status":{"phase":"completed","backupId":"backup-id","serverName":"postgresql"}}`
	sourceCluster := `{"metadata":{"uid":"source-uid","annotations":{"e2e.inari.io/allow-nightly-reset":"true"}},"spec":{"bootstrap":{"recovery":{"backup":{"name":"e2e-nightly-reset-current"}}}}}`
	clusterReads := 0
	runner := &stubRunner{}
	runner.handler = func(_, _ string, args []string) (string, string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "get application inari-e2e-platform-config"):
			return application, "", nil
		case strings.Contains(joined, "get backup e2e-nightly-reset-current"):
			return currentBackup, "", nil
		case strings.Contains(joined, "get cluster postgresql"):
			clusterReads++
			if clusterReads > 1 {
				return "", "not found", errors.New("not found")
			}
			return sourceCluster, "", nil
		case strings.Contains(joined, "get pvc postgresql-1"):
			return `{"metadata":{"uid":"old-pvc-uid"}}`, "", nil
		case strings.Contains(joined, "delete"):
			return `{}`, "", nil
		default:
			return "", "unexpected command", errors.New("unexpected command: " + joined)
		}
	}
	ops := NewKubeOps(cfg, runner)
	ops.currentBackup = BackupInfo{UID: "backup-uid", BackupID: "backup-id", RunID: "run", ServerName: "postgresql"}
	deleted, err := ops.DeleteSource(context.Background(), SourceState{ClusterUID: "source-uid", PVCUIDs: map[string]string{"postgresql-1": "old-pvc-uid"}})
	if err != nil || !deleted {
		t.Fatalf("valid deletion fixture failed: deleted=%t err=%v", deleted, err)
	}
	requireRawUIDDelete(t, runner.calls, "/apis/postgresql.cnpg.io/v1/namespaces/inari-e2e/clusters/postgresql", "source-uid")
	requireRawUIDDelete(t, runner.calls, "/api/v1/namespaces/inari-e2e/persistentvolumeclaims/postgresql-1", "old-pvc-uid")
}

func TestReplaceBackupUsesUIDPreconditionAndWaitsForDeletion(t *testing.T) {
	cfg := testConfig(t)
	_, marker, source := validBackupFixture()
	created := false
	runner := &stubRunner{}
	runner.handler = func(_, _ string, args []string) (string, string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "get backup e2e-nightly-reset-current"):
			if !created {
				return `{"metadata":{"uid":"previous-backup-uid"}}`, "", nil
			}
			return `{"metadata":{"name":"e2e-nightly-reset-current","uid":"new-backup-uid","labels":{"e2e.inari.io/reset-run":"` + marker.RunID + `"}},"spec":{"method":"plugin","target":"primary","cluster":{"name":"postgresql"}},"status":{"phase":"completed","backupId":"backup-id","serverName":"postgresql","startedAt":"2026-12-09T01:00:01Z","stoppedAt":"2026-12-09T01:00:02Z"}}`, "", nil
		case strings.Contains(joined, "delete"):
			return `{}`, "", nil
		case strings.Contains(joined, "create -f -"):
			created = true
			return `{}`, "", nil
		default:
			return "", "unexpected command", errors.New("unexpected command: " + joined)
		}
	}
	// Once deletion is observed, the first read before create must be NotFound.
	originalHandler := runner.handler
	runner.handler = func(stdin, name string, args []string) (string, string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "get backup e2e-nightly-reset-current") && !created {
			for _, call := range runner.calls {
				if strings.Contains(strings.Join(call.args, " "), "delete") {
					return "", "not found", errors.New("not found")
				}
			}
		}
		return originalHandler(stdin, name, args)
	}
	ops := NewKubeOps(cfg, runner)
	backup, previousUID, err := ops.ReplaceBackup(context.Background(), marker, source)
	if err != nil || previousUID != "previous-backup-uid" || backup.UID != "new-backup-uid" {
		t.Fatalf("valid replacement failed: backup=%+v previous=%q err=%v", backup, previousUID, err)
	}
	requireRawUIDDelete(t, runner.calls, "/apis/postgresql.cnpg.io/v1/namespaces/inari-e2e/backups/e2e-nightly-reset-current", "previous-backup-uid")
}

func TestReplaceBackupCreatesCurrentWhenNoPreviousExists(t *testing.T) {
	cfg := testConfig(t)
	_, marker, source := validBackupFixture()
	created := false
	runner := &stubRunner{handler: func(_, _ string, args []string) (string, string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "get backup e2e-nightly-reset-current"):
			if !created {
				return "", "not found", errors.New("not found")
			}
			return `{"metadata":{"name":"e2e-nightly-reset-current","uid":"first-backup-uid","labels":{"e2e.inari.io/reset-run":"` + marker.RunID + `"}},"spec":{"method":"plugin","target":"primary","cluster":{"name":"postgresql"}},"status":{"phase":"completed","backupId":"backup-id","serverName":"postgresql","startedAt":"2026-12-09T01:00:01Z","stoppedAt":"2026-12-09T01:00:02Z"}}`, "", nil
		case strings.Contains(joined, "create -f -"):
			created = true
			return `{}`, "", nil
		default:
			return "", "unexpected command", errors.New("unexpected command: " + joined)
		}
	}}
	ops := NewKubeOps(cfg, runner)
	backup, previousUID, err := ops.ReplaceBackup(context.Background(), marker, source)
	if err != nil || previousUID != "" || backup.UID != "first-backup-uid" {
		t.Fatalf("first current Backup creation failed: backup=%+v previous=%q err=%v", backup, previousUID, err)
	}
	for _, call := range runner.calls {
		if strings.Contains(strings.Join(call.args, " "), "delete") {
			t.Fatalf("first Backup creation deleted an absent predecessor: %+v", runner.calls)
		}
	}
}

func TestReplaceBackupRejectsConcurrentReplacementDuringDeletion(t *testing.T) {
	cfg := testConfig(t)
	_, marker, source := validBackupFixture()
	deleted := false
	created := false
	runner := &stubRunner{handler: func(_, _ string, args []string) (string, string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "get backup e2e-nightly-reset-current"):
			if deleted {
				return `{"metadata":{"uid":"concurrent-new-uid"}}`, "", nil
			}
			return `{"metadata":{"uid":"previous-backup-uid"}}`, "", nil
		case strings.Contains(joined, "delete"):
			deleted = true
			return `{}`, "", nil
		case strings.Contains(joined, "create -f -"):
			created = true
			return `{}`, "", nil
		default:
			return "", "unexpected command", errors.New("unexpected command: " + joined)
		}
	}}
	ops := NewKubeOps(cfg, runner)
	_, _, err := ops.ReplaceBackup(context.Background(), marker, source)
	if err == nil || !strings.Contains(err.Error(), "replaced concurrently") {
		t.Fatalf("concurrent Backup replacement was accepted: %v", err)
	}
	if created {
		t.Fatal("concurrent replacement did not block new Backup creation")
	}
}

func TestReplaceBackupFailsClosedWhenPreviousBackupReadFails(t *testing.T) {
	cfg := testConfig(t)
	_, marker, source := validBackupFixture()
	runner := &stubRunner{handler: func(_, _ string, args []string) (string, string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "create") {
			return `{}`, "", nil
		}
		return "", "forbidden", errors.New("forbidden")
	}}
	ops := NewKubeOps(cfg, runner)
	ops.backupTimeout = time.Millisecond
	_, _, err := ops.ReplaceBackup(context.Background(), marker, source)
	if err == nil {
		t.Fatal("Backup read failure did not fail closed")
	}
	for _, call := range runner.calls {
		joined := strings.Join(call.args, " ")
		if strings.Contains(joined, "create") || strings.Contains(joined, "delete") {
			t.Fatalf("Backup read failure authorized a mutation: %+v", runner.calls)
		}
	}
}

func TestWaitRecoveryValidatesFreshClusterAndStableServices(t *testing.T) {
	cfg := testConfig(t)
	backup, _, source := validBackupFixture()
	source.PVCUIDs = map[string]string{"postgresql-1": "old-1", "postgresql-2": "old-2", "postgresql-3": "old-3"}
	cluster := `{"metadata":{"uid":"restored-uid"},"spec":{"instances":3,"bootstrap":{"recovery":{"backup":{"name":"e2e-nightly-reset-current"}}}},"status":{"instances":3,"readyInstances":3,"phase":"Cluster in healthy state"}}`
	application := `{"spec":{"syncPolicy":{"automated":{"selfHeal":true}}},"status":{"sync":{"status":"Synced"}}}`
	currentBackup := `{"metadata":{"uid":"` + backup.UID + `"}}`
	pvcs := `{"items":[` +
		`{"metadata":{"name":"postgresql-1","uid":"new-1","labels":{"cnpg.io/cluster":"postgresql"}}},` +
		`{"metadata":{"name":"postgresql-2","uid":"new-2","labels":{"cnpg.io/cluster":"postgresql"}}},` +
		`{"metadata":{"name":"postgresql-3","uid":"new-3","labels":{"cnpg.io/cluster":"postgresql"}}}]}`
	missingR := true
	runner := &stubRunner{handler: func(_, _ string, args []string) (string, string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "get cluster postgresql"):
			return cluster, "", nil
		case strings.Contains(joined, "get application inari-e2e-platform-config"):
			return application, "", nil
		case strings.Contains(joined, "get backup e2e-nightly-reset-current"):
			return currentBackup, "", nil
		case strings.Contains(joined, "get pvc -o json"):
			return pvcs, "", nil
		case joined == "-n inari-e2e get service postgresql-r -o json":
			if missingR {
				return "", "not found", errors.New("not found")
			}
			return `{}`, "", nil
		case strings.Contains(joined, "get service postgresql-rw") || strings.Contains(joined, "get service postgresql-ro"):
			return `{}`, "", nil
		default:
			return "", "unexpected command", errors.New("unexpected command: " + joined)
		}
	}}
	ops := NewKubeOps(cfg, runner)
	_, err := ops.WaitRecovery(context.Background(), source, backup)
	if err == nil || !strings.Contains(err.Error(), "postgresql-r") {
		t.Fatalf("recovery accepted a missing postgresql-r service: %v", err)
	}
	missingR = false
	restore, err := ops.WaitRecovery(context.Background(), source, backup)
	if err != nil || restore.ClusterUID != "restored-uid" || len(restore.PVCUIDs) != 3 {
		t.Fatalf("healthy fresh recovery was rejected: restore=%+v err=%v", restore, err)
	}
	source.PVCUIDs["postgresql-1"] = "new-1"
	if _, err := ops.WaitRecovery(context.Background(), source, backup); err == nil || !strings.Contains(err.Error(), "reused old PVC") {
		t.Fatalf("recovery reused an old PVC without failing: %v", err)
	}
}

func TestKubectlErrorIsRedacted(t *testing.T) {
	cfg := testConfig(t)
	runner := &stubRunner{err: errors.New("exit 1"), stderr: "secret-access-key=canary"}
	ops := NewKubeOps(cfg, runner)
	_, err := ops.kubectl(context.Background(), cfg.Namespace, "", "get", "cluster", "postgresql")
	if err == nil || strings.Contains(err.Error(), "canary") {
		t.Fatalf("kubectl error leaked credential: %v", err)
	}
}
