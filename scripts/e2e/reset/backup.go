package main

import (
	"fmt"
	"time"
)

// BackupInfo is the sanitized identity needed to bind one reset to one fresh
// physical backup. Secret references and credential material are not retained.
type BackupInfo struct {
	UID         string    `json:"uid"`
	Name        string    `json:"name"`
	RunID       string    `json:"runId"`
	ClusterName string    `json:"clusterName"`
	Method      string    `json:"method"`
	Target      string    `json:"target"`
	Phase       string    `json:"phase"`
	BackupID    string    `json:"backupId"`
	ServerName  string    `json:"serverName"`
	StartedAt   time.Time `json:"startedAt"`
	StoppedAt   time.Time `json:"stoppedAt"`
}

func validateBackup(backup BackupInfo, previousUID string, marker Marker, source SourceState) error {
	if backup.UID == "" {
		return fmt.Errorf("backup UID is required")
	}
	if previousUID != "" && backup.UID == previousUID {
		return fmt.Errorf("backup UID %q was reused instead of created fresh", backup.UID)
	}
	if backup.Name != resetBackupName {
		return fmt.Errorf("backup name %q does not match %s", backup.Name, resetBackupName)
	}
	if backup.RunID != marker.RunID {
		return fmt.Errorf("backup run %q does not match marker run %q", backup.RunID, marker.RunID)
	}
	if backup.ClusterName != resetClusterName {
		return fmt.Errorf("backup cluster %q does not match %s", backup.ClusterName, resetClusterName)
	}
	if backup.Method != "plugin" {
		return fmt.Errorf("backup method %q is not plugin", backup.Method)
	}
	if backup.Target != "primary" {
		return fmt.Errorf("backup target %q is not primary", backup.Target)
	}
	if backup.Phase != "completed" {
		return fmt.Errorf("backup phase %q is not completed", backup.Phase)
	}
	if backup.BackupID == "" {
		return fmt.Errorf("backupId is required")
	}
	if backup.ServerName != source.ServerName {
		return fmt.Errorf("backup serverName %q does not match source %q", backup.ServerName, source.ServerName)
	}
	if backup.StartedAt.IsZero() {
		return fmt.Errorf("startedAt is required")
	}
	if backup.StoppedAt.IsZero() {
		return fmt.Errorf("stoppedAt is required")
	}
	if backup.StartedAt.Before(marker.CommittedAt) || backup.StoppedAt.Before(marker.CommittedAt) {
		return fmt.Errorf("backup predates the marker commit")
	}
	if backup.StoppedAt.Before(backup.StartedAt) {
		return fmt.Errorf("stoppedAt predates startedAt")
	}
	if marker.SourceClusterUID != source.ClusterUID {
		return fmt.Errorf("marker source %q does not match current source %q", marker.SourceClusterUID, source.ClusterUID)
	}
	return nil
}
