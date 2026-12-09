package main

import (
	"strings"
	"testing"
	"time"
)

func validBackupFixture() (BackupInfo, Marker, SourceState) {
	marker := Marker{
		RunID:            "12345678-1234-1234-1234-123456789abc",
		Nonce:            "nonce",
		SourceClusterUID: "source-uid",
		CommittedAt:      time.Date(2026, 12, 9, 1, 0, 0, 0, time.UTC),
	}
	source := SourceState{ClusterUID: "source-uid", ServerName: "postgresql"}
	backup := BackupInfo{
		UID:         "new-backup-uid",
		Name:        resetBackupName,
		RunID:       marker.RunID,
		ClusterName: resetClusterName,
		Method:      "plugin",
		Target:      "primary",
		Phase:       "completed",
		BackupID:    "20261209T010100",
		ServerName:  "postgresql",
		StartedAt:   marker.CommittedAt.Add(time.Second),
		StoppedAt:   marker.CommittedAt.Add(2 * time.Second),
	}
	return backup, marker, source
}

func TestValidateBackupAcceptsFreshCompletedIdentity(t *testing.T) {
	backup, marker, source := validBackupFixture()
	if err := validateBackup(backup, "previous-backup-uid", marker, source); err != nil {
		t.Fatalf("fresh backup rejected: %v", err)
	}
}

func TestValidateBackupRejectsEveryUnsafeIdentity(t *testing.T) {
	cases := map[string]struct {
		mutate func(*BackupInfo, *Marker, *SourceState, *string)
		want   string
	}{
		"missing uid":       {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.UID = "" }, "UID"},
		"reused uid":        {func(b *BackupInfo, _ *Marker, _ *SourceState, previous *string) { b.UID = *previous }, "reused"},
		"wrong fixed name":  {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.Name = "other" }, resetBackupName},
		"wrong run":         {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.RunID = "other-run" }, "run"},
		"wrong cluster":     {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.ClusterName = "other" }, "cluster"},
		"wrong method":      {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.Method = "barmanObjectStore" }, "method"},
		"wrong target":      {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.Target = "prefer-standby" }, "target"},
		"pending":           {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.Phase = "running" }, "completed"},
		"failed":            {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.Phase = "failed" }, "completed"},
		"missing backup id": {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.BackupID = "" }, "backupId"},
		"wrong server":      {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.ServerName = "other" }, "serverName"},
		"missing start":     {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.StartedAt = time.Time{} }, "startedAt"},
		"missing stop":      {func(b *BackupInfo, _ *Marker, _ *SourceState, _ *string) { b.StoppedAt = time.Time{} }, "stoppedAt"},
		"marker after backup": {func(_ *BackupInfo, m *Marker, _ *SourceState, _ *string) {
			m.CommittedAt = m.CommittedAt.Add(time.Hour)
		}, "marker"},
		"source changed": {func(_ *BackupInfo, _ *Marker, s *SourceState, _ *string) { s.ClusterUID = "different" }, "source"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			backup, marker, source := validBackupFixture()
			previous := "previous-backup-uid"
			tc.mutate(&backup, &marker, &source, &previous)
			err := validateBackup(backup, previous, marker, source)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want substring %q", err, tc.want)
			}
		})
	}
}
