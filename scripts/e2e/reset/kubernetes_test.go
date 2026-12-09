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
}

func (r *stubRunner) Run(_ context.Context, stdin, name string, args ...string) (string, string, error) {
	r.calls = append(r.calls, recordedCommand{stdin: stdin, name: name, args: append([]string(nil), args...)})
	if r.responses != nil {
		for needle, output := range r.responses {
			if strings.Contains(strings.Join(args, " "), needle) {
				return output, "", nil
			}
		}
	}
	return r.stdout, r.stderr, r.err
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

func TestKubectlErrorIsRedacted(t *testing.T) {
	cfg := testConfig(t)
	runner := &stubRunner{err: errors.New("exit 1"), stderr: "secret-access-key=canary"}
	ops := NewKubeOps(cfg, runner)
	_, err := ops.kubectl(context.Background(), cfg.Namespace, "", "get", "cluster", "postgresql")
	if err == nil || strings.Contains(err.Error(), "canary") {
		t.Fatalf("kubectl error leaked credential: %v", err)
	}
}
