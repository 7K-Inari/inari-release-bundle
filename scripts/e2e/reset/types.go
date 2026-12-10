package main

import "time"

// BarmanPlugin is the only Cluster field the reset may mutate.
type BarmanPlugin struct {
	Name             string `json:"name"`
	IsWALArchiver    bool   `json:"isWALArchiver"`
	BarmanObjectName string `json:"barmanObjectName"`
	ServerName       string `json:"serverName"`
}

type SourceState struct {
	ClusterUID string            `json:"clusterUid"`
	ServerName string            `json:"serverName"`
	Plugins    []BarmanPlugin    `json:"plugins"`
	PVCUIDs    map[string]string `json:"pvcUids"`
}

type Marker struct {
	RunID            string    `json:"runId"`
	Nonce            string    `json:"nonce"`
	SourceClusterUID string    `json:"sourceClusterUid"`
	CommittedAt      time.Time `json:"committedAt"`
	LSN              string    `json:"lsn"`
}

type RestoreState struct {
	ClusterUID string            `json:"clusterUid"`
	BackupUID  string            `json:"backupUid"`
	PVCUIDs    map[string]string `json:"pvcUids"`
}

type ResetState struct {
	SchemaVersion int          `json:"schemaVersion"`
	RunID         string       `json:"runId"`
	SourceSHA     string       `json:"sourceSha"`
	Marker        Marker       `json:"marker"`
	Backup        BackupInfo   `json:"backup"`
	Restore       RestoreState `json:"restore"`
	NewServerName string       `json:"newServerName"`
	Phase         string       `json:"phase"`
}
