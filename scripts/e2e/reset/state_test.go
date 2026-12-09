package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type fakeResetOps struct {
	calls             []string
	source            SourceState
	quiesce           QuiesceState
	marker            Marker
	backup            BackupInfo
	previousBackupUID string
	restore           RestoreState
	failAt            string
	deleteStarted     bool
}

func newFakeResetOps() *fakeResetOps {
	backup, marker, source := validBackupFixture()
	source.Plugins = []BarmanPlugin{{Name: barmanPluginName, IsWALArchiver: true, BarmanObjectName: resetObjectStore, ServerName: source.ServerName}}
	source.PVCUIDs = map[string]string{"postgresql-1": "old-pvc"}
	return &fakeResetOps{
		source:            source,
		quiesce:           QuiesceState{PolicyNames: []string{"policy"}, PodNames: []string{"server-pod"}},
		marker:            marker,
		backup:            backup,
		previousBackupUID: "previous-backup-uid",
		restore:           RestoreState{ClusterUID: "restored-uid", BackupUID: backup.UID, PVCUIDs: map[string]string{"postgresql-1": "new-pvc"}},
	}
}

func (f *fakeResetOps) fail(name string) error {
	if f.failAt == name {
		return errors.New("injected " + name + " failure")
	}
	return nil
}
func (f *fakeResetOps) ValidateSource(context.Context) (SourceState, error) {
	f.calls = append(f.calls, "validate")
	return f.source, f.fail("validate")
}
func (f *fakeResetOps) Quiesce(context.Context, string) (QuiesceState, error) {
	f.calls = append(f.calls, "quiesce")
	return f.quiesce, f.fail("quiesce")
}
func (f *fakeResetOps) WriteMarker(context.Context, string, string, string) (Marker, error) {
	f.calls = append(f.calls, "marker")
	return f.marker, f.fail("marker")
}
func (f *fakeResetOps) EnsureSourcePlugin(context.Context, string) error {
	f.calls = append(f.calls, "ensure-plugin")
	return f.fail("ensure-plugin")
}
func (f *fakeResetOps) ReplaceBackup(context.Context, Marker, SourceState) (BackupInfo, string, error) {
	f.calls = append(f.calls, "replace-backup")
	return f.backup, f.previousBackupUID, f.fail("replace-backup")
}
func (f *fakeResetOps) SetPlugins(_ context.Context, plugins []BarmanPlugin) error {
	if len(plugins) == 0 {
		f.calls = append(f.calls, "set-plugins:0")
		return f.fail("disable-plugins")
	}
	f.calls = append(f.calls, "set-plugins:"+plugins[0].ServerName)
	if len(f.source.Plugins) > 0 && plugins[0].ServerName == f.source.Plugins[0].ServerName {
		return f.fail("restore-plugins")
	}
	return f.fail("enable-plugins")
}
func (f *fakeResetOps) DeleteSource(context.Context, SourceState) (bool, error) {
	f.calls = append(f.calls, "delete-source")
	return f.deleteStarted, f.fail("delete-source")
}
func (f *fakeResetOps) WaitRecovery(context.Context, SourceState, BackupInfo) (RestoreState, error) {
	f.calls = append(f.calls, "wait-recovery")
	return f.restore, f.fail("wait-recovery")
}
func (f *fakeResetOps) VerifyDirectContent(context.Context, Marker, RestoreState) error {
	f.calls = append(f.calls, "verify-content")
	return f.fail("verify-content")
}
func (f *fakeResetOps) Unquiesce(context.Context, QuiesceState) error {
	f.calls = append(f.calls, "unquiesce")
	return f.fail("unquiesce")
}
func (f *fakeResetOps) RecycleClients(context.Context, QuiesceState) error {
	f.calls = append(f.calls, "recycle")
	return f.fail("recycle")
}
func (f *fakeResetOps) ValidateRecovered(context.Context, ResetState) error {
	f.calls = append(f.calls, "validate-recovered")
	return f.fail("validate-recovered")
}

type rollbackContextOps struct {
	*fakeResetOps
	contextErrs []error
}

func (f *rollbackContextOps) SetPlugins(ctx context.Context, plugins []BarmanPlugin) error {
	f.contextErrs = append(f.contextErrs, ctx.Err())
	return f.fakeResetOps.SetPlugins(ctx, plugins)
}

func (f *rollbackContextOps) Unquiesce(ctx context.Context, state QuiesceState) error {
	f.contextErrs = append(f.contextErrs, ctx.Err())
	return f.fakeResetOps.Unquiesce(ctx, state)
}

func testConfig(t *testing.T) Config {
	env := validResetEnv()
	cfg, err := loadConfig(envFor(env))
	if err != nil {
		t.Fatal(err)
	}
	cfg.OutDir = t.TempDir()
	cfg.EvidenceDir = t.TempDir()
	cfg.StateFile = filepath.Join(cfg.EvidenceDir, "state.json")
	return cfg
}

func TestRecoverOrdersFreshBackupBeforeDeletionAndProofBeforeReenable(t *testing.T) {
	cfg := testConfig(t)
	ops := newFakeResetOps()
	report := &Report{RunID: cfg.RunID}
	if err := executeRecover(context.Background(), cfg, ops, report); err != nil {
		t.Fatalf("recover failed: %v", err)
	}
	want := []string{"validate", "quiesce", "marker", "ensure-plugin", "replace-backup", "set-plugins:0", "delete-source", "wait-recovery", "verify-content", "unquiesce", "recycle"}
	if !reflect.DeepEqual(ops.calls, want) {
		t.Fatalf("calls=%v want %v", ops.calls, want)
	}
	state, err := readState(cfg.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if state.Phase != "content-verified" || state.NewServerName == state.Backup.ServerName {
		t.Fatalf("invalid recovered state: %+v", state)
	}
	for _, name := range []string{"marker.json", "backup.json", "restore.json", "cleanup.json", "dr-values.yaml"} {
		if _, err := os.Stat(filepath.Join(cfg.EvidenceDir, name)); err != nil {
			t.Errorf("required evidence %s: %v", name, err)
		}
	}

	ops.calls = nil
	if err := executeReenable(context.Background(), cfg, ops, report); err != nil {
		t.Fatalf("reenable failed: %v", err)
	}
	want = []string{"validate-recovered", "set-plugins:" + state.NewServerName}
	if !reflect.DeepEqual(ops.calls, want) {
		t.Fatalf("re-enable calls=%v want %v", ops.calls, want)
	}
}

func TestPreDeletionFailuresNeverDeleteAndRestoreQuiesce(t *testing.T) {
	for _, failAt := range []string{"quiesce", "marker", "ensure-plugin", "replace-backup", "disable-plugins"} {
		t.Run(failAt, func(t *testing.T) {
			cfg := testConfig(t)
			ops := newFakeResetOps()
			ops.failAt = failAt
			report := &Report{RunID: cfg.RunID}
			err := executeRecover(context.Background(), cfg, ops, report)
			if err == nil {
				t.Fatal("expected failure")
			}
			joined := strings.Join(ops.calls, ",")
			if strings.Contains(joined, "delete-source") || strings.Contains(joined, "wait-recovery") {
				t.Fatalf("unsafe calls after %s: %v", failAt, ops.calls)
			}
			if !strings.Contains(joined, "unquiesce") || !strings.Contains(joined, "set-plugins:postgresql") {
				t.Fatalf("rollback missing after %s: %v", failAt, ops.calls)
			}
			if !report.Failed() {
				t.Fatal("failure was not recorded")
			}
		})
	}
}

func TestPreDeletionRollbackSurvivesCancellation(t *testing.T) {
	cfg := testConfig(t)
	ops := &rollbackContextOps{fakeResetOps: newFakeResetOps()}
	ops.failAt = "marker"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := executeRecover(ctx, cfg, ops, &Report{RunID: cfg.RunID}); err == nil {
		t.Fatal("expected marker failure")
	}
	if len(ops.contextErrs) != 2 {
		t.Fatalf("rollback did not restore plugins and quiesce: %v", ops.calls)
	}
	for _, err := range ops.contextErrs {
		if err != nil {
			t.Fatalf("rollback inherited canceled operation context: %v", err)
		}
	}
}

func TestEvidenceFailuresRespectDeletionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name         string
		artifact     string
		postDeletion bool
	}{
		{name: "marker evidence", artifact: "marker.json"},
		{name: "backup evidence", artifact: "backup.json"},
		{name: "restore evidence", artifact: "restore.json", postDeletion: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(t)
			if err := os.Mkdir(filepath.Join(cfg.EvidenceDir, tc.artifact), 0o755); err != nil {
				t.Fatal(err)
			}
			ops := newFakeResetOps()
			ops.deleteStarted = true
			report := &Report{RunID: cfg.RunID}
			err := executeRecover(context.Background(), cfg, ops, report)
			if err == nil || !report.Failed() {
				t.Fatal("evidence failure was not surfaced")
			}
			joined := strings.Join(ops.calls, ",")
			deleted := strings.Contains(joined, "delete-source")
			if deleted != tc.postDeletion {
				t.Fatalf("unexpected deletion boundary for %s: %v", tc.artifact, ops.calls)
			}
			if tc.postDeletion {
				if strings.Contains(joined, "verify-content") || strings.Contains(joined, "unquiesce") {
					t.Fatalf("post-deletion evidence failure released quarantine: %v", ops.calls)
				}
			} else if !strings.Contains(joined, "unquiesce") || !strings.Contains(joined, "set-plugins:postgresql") {
				t.Fatalf("pre-deletion evidence failure did not roll back: %v", ops.calls)
			}
		})
	}
}

func TestInvalidBackupStopsBeforeDeletion(t *testing.T) {
	cfg := testConfig(t)
	ops := newFakeResetOps()
	ops.backup.Phase = "failed"
	report := &Report{RunID: cfg.RunID}
	if err := executeRecover(context.Background(), cfg, ops, report); err == nil {
		t.Fatal("expected invalid backup failure")
	}
	if strings.Contains(strings.Join(ops.calls, ","), "delete-source") {
		t.Fatalf("deleted source with invalid backup: %v", ops.calls)
	}
}

func TestPostDeletionFailureKeepsQuarantineAndDoesNotInitdb(t *testing.T) {
	for _, failAt := range []string{"delete-source", "wait-recovery", "verify-content"} {
		t.Run(failAt, func(t *testing.T) {
			cfg := testConfig(t)
			ops := newFakeResetOps()
			ops.failAt = failAt
			ops.deleteStarted = true
			report := &Report{RunID: cfg.RunID}
			if err := executeRecover(context.Background(), cfg, ops, report); err == nil {
				t.Fatal("expected failure")
			}
			joined := strings.Join(ops.calls, ",")
			if strings.Contains(joined, "unquiesce") || strings.Contains(joined, "set-plugins:postgresql-") {
				t.Fatalf("unsafe post-deletion cleanup: %v", ops.calls)
			}
		})
	}
}

func TestDeleteFailureBeforeDeletionRollsBack(t *testing.T) {
	cfg := testConfig(t)
	ops := newFakeResetOps()
	ops.failAt = "delete-source"
	ops.deleteStarted = false
	if err := executeRecover(context.Background(), cfg, ops, &Report{RunID: cfg.RunID}); err == nil {
		t.Fatal("expected failure")
	}
	joined := strings.Join(ops.calls, ",")
	if !strings.Contains(joined, "unquiesce") || !strings.Contains(joined, "set-plugins:postgresql") {
		t.Fatalf("pre-delete rollback missing: %v", ops.calls)
	}
}
