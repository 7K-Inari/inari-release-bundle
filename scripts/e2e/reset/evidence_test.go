package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func validStateFixture() ResetState {
	backup, marker, _ := validBackupFixture()
	return ResetState{
		SchemaVersion: 1,
		RunID:         marker.RunID,
		SourceSHA:     "b370b96a10c0afd7dec8447b8f37c9e015ccc380",
		Marker:        marker,
		Backup:        backup,
		Restore: RestoreState{
			ClusterUID: "restored-uid",
			BackupUID:  backup.UID,
			PVCUIDs:    map[string]string{"postgresql-1": "new-pvc-1"},
		},
		NewServerName: "postgresql-12345678",
		Phase:         "content-verified",
	}
}

func TestReportWritesRedactedEvidenceAndConcreteJUnit(t *testing.T) {
	dir := t.TempDir()
	report := &Report{RunID: "run"}
	report.Add("backup", errors.New("failed"), "secret-access-key=canary token: also-canary")
	if !report.Failed() {
		t.Fatal("report with a failure did not fail")
	}
	if err := report.Write(filepath.Join(dir, "report.json")); err != nil {
		t.Fatal(err)
	}
	if err := report.WriteJUnit(filepath.Join(dir, "junit.xml")); err != nil {
		t.Fatal(err)
	}
	if err := report.WriteTimings(filepath.Join(dir, "timings.json")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"report.json", "junit.xml", "timings.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if strings.Contains(text, "canary") {
			t.Fatalf("%s leaked credential canary: %s", name, text)
		}
		if name == "junit.xml" && (!strings.Contains(text, `tests="1"`) || !strings.Contains(text, `<failure`) || !strings.Contains(text, `name="backup"`)) {
			t.Fatalf("invalid failure JUnit: %s", text)
		}
	}
}

func TestRedactCoversCredentialKeyForms(t *testing.T) {
	for _, input := range []string{
		"client-secret=canary",
		`"clientSecret":"canary"`,
		"ACCESS_KEY_ID=canary",
		`"secret": "canary"`,
	} {
		if got := redact(input); strings.Contains(got, "canary") {
			t.Errorf("credential leaked through %q: %q", input, got)
		}
	}
	if got := redact("postgresql service unavailable"); got != "postgresql service unavailable" {
		t.Fatalf("non-secret diagnostic was changed: %q", got)
	}
}

func TestEmptyReportIsFailureRatherThanSkippedSuccess(t *testing.T) {
	report := &Report{RunID: "run"}
	if err := report.WriteJUnit(filepath.Join(t.TempDir(), "junit.xml")); err != nil {
		t.Fatal(err)
	}
	if !report.Failed() {
		t.Fatal("empty report must synthesize a failure")
	}
}

func TestStateAndDRValuesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	state := validStateFixture()
	state.Marker.CommittedAt = time.Date(2026, 12, 9, 1, 2, 3, 0, time.UTC)
	statePath := filepath.Join(dir, "state.json")
	if err := writeState(statePath, state); err != nil {
		t.Fatal(err)
	}
	got, err := readState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got.Restore.ClusterUID != state.Restore.ClusterUID || got.Backup.UID != state.Backup.UID || got.NewServerName != state.NewServerName {
		t.Fatalf("state mismatch: got %+v want %+v", got, state)
	}
	valuesPath := filepath.Join(dir, "dr-values.yaml")
	if err := writeDRValues(valuesPath, state); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(valuesPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{state.RunID, state.Marker.Nonce, state.Backup.UID, state.Restore.ClusterUID, state.NewServerName} {
		if !strings.Contains(string(raw), required) {
			t.Errorf("DR values missing %q:\n%s", required, raw)
		}
	}
}

func TestReadStateRejectsInvalidIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"schemaVersion":1,"runId":"","restore":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readState(path); err == nil {
		t.Fatal("invalid state accepted")
	}
}
