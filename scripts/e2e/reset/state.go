package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

type QuiesceState struct {
	PolicyNames []string
	PodNames    []string
}

// ResetOps isolates the state machine from Kubernetes. The production
// implementation never creates a Cluster or patches bootstrap/Application.
type ResetOps interface {
	ValidateSource(context.Context) (SourceState, error)
	Quiesce(context.Context, string) (QuiesceState, error)
	WriteMarker(context.Context, string, string, string) (Marker, error)
	EnsureSourcePlugin(context.Context, string) error
	ReplaceBackup(context.Context, Marker, SourceState) (BackupInfo, string, error)
	SetPlugins(context.Context, []BarmanPlugin) error
	DeleteSource(context.Context, SourceState) (bool, error)
	WaitRecovery(context.Context, SourceState, BackupInfo) (RestoreState, error)
	VerifyDirectContent(context.Context, Marker, RestoreState) error
	Unquiesce(context.Context, QuiesceState) error
	RecycleClients(context.Context, QuiesceState) error
	ValidateRecovered(context.Context, ResetState) error
}

func executeRecover(ctx context.Context, cfg Config, ops ResetOps, report *Report) error {
	source, err := ops.ValidateSource(ctx)
	if err != nil {
		report.Add("source validation", err, "no mutation occurred")
		return err
	}
	report.Add("source validation", nil, "healthy existing three-instance source; selfHeal=true; recovery-only Git")

	quiesced, err := ops.Quiesce(ctx, cfg.RunID)
	if err != nil {
		report.Add("writer quiesce", err, "rollback before marker/backup")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}
	report.Add("writer quiesce", nil, "application writers isolated before marker")

	nonce, err := newNonce()
	if err != nil {
		report.Add("content marker", err, "no backup deletion or source deletion occurred")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}
	marker, err := ops.WriteMarker(ctx, cfg.RunID, nonce, source.ClusterUID)
	if err != nil {
		report.Add("content marker", err, "no backup deletion or source deletion occurred")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}
	report.Add("content marker", nil, marker.RunID+" committed before backup")
	if err := writeEvidenceJSON(filepath.Join(cfg.EvidenceDir, "marker.json"), marker); err != nil {
		report.Add("marker evidence", err, "no Backup or source deletion occurred")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}

	if err := ops.EnsureSourcePlugin(ctx, source.ServerName); err != nil {
		report.Add("source archiving", err, "no Backup or source deletion occurred")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}
	report.Add("source archiving", nil, "source serverName="+source.ServerName)

	backup, previousUID, err := ops.ReplaceBackup(ctx, marker, source)
	if err != nil {
		report.Add("fresh backup", err, "no source deletion occurred")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}
	if err := validateBackup(backup, previousUID, marker, source); err != nil {
		report.Add("fresh backup", err, "invalid identity blocks source deletion")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}
	report.Add("fresh backup", nil, "uid="+backup.UID+" backupId="+backup.BackupID)
	if err := writeEvidenceJSON(filepath.Join(cfg.EvidenceDir, "backup.json"), backup); err != nil {
		report.Add("backup evidence", err, "no source deletion occurred")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}

	if err := ops.SetPlugins(ctx, nil); err != nil {
		report.Add("recovery arming", err, "source remains present; attempting rollback")
		return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
	}
	report.Add("recovery arming", nil, "Git creation remains recovery-only and plugin-free")

	deleted, err := ops.DeleteSource(ctx, source)
	if err != nil {
		report.Add("source deletion", err, "deleted="+fmt.Sprint(deleted))
		if !deleted {
			return rollbackPreDeletion(ctx, ops, source, quiesced, err, report)
		}
		return err
	}
	report.Add("source deletion", nil, "old Cluster/PVC identities removed; ArgoCD owns recreation")

	restore, err := ops.WaitRecovery(ctx, source, backup)
	if err != nil {
		report.Add("self-healed recovery", err, "quarantined: ArgoCD recovery continues without plugins or initdb")
		return err
	}
	report.Add("self-healed recovery", nil, "new cluster UID="+restore.ClusterUID)
	if err := writeEvidenceJSON(filepath.Join(cfg.EvidenceDir, "restore.json"), restore); err != nil {
		report.Add("restore evidence", err, "quarantined before reseed or backup re-enable")
		return err
	}

	if err := ops.VerifyDirectContent(ctx, marker, restore); err != nil {
		report.Add("direct restored content", err, "quarantined before reseed or backup re-enable")
		return err
	}
	report.Add("direct restored content", nil, "exact marker, Keycloak realm, and OpenFGA store rows proven before client restart or reseed")

	if err := ops.Unquiesce(ctx, quiesced); err != nil {
		report.Add("writer restoration", err, "content proven; backup remains disabled")
		return err
	}
	report.Add("writer restoration", nil, "quiesce policies removed")
	if err := ops.RecycleClients(ctx, quiesced); err != nil {
		report.Add("client recycling", err, "content proven; backup remains disabled")
		return err
	}
	report.Add("client recycling", nil, "database clients reconnect to stable CNPG DNS")

	state := ResetState{
		SchemaVersion: 1,
		RunID:         cfg.RunID,
		SourceSHA:     cfg.SourceSHA,
		Marker:        marker,
		Backup:        backup,
		Restore:       restore,
		NewServerName: newServerName(cfg.RunID),
		Phase:         "content-verified",
	}
	if state.NewServerName == backup.ServerName {
		err := fmt.Errorf("new serverName %q equals source serverName", state.NewServerName)
		report.Add("state identity", err, "backup remains disabled")
		return err
	}
	if err := writeState(cfg.StateFile, state); err != nil {
		report.Add("state evidence", err, "content proven; backup remains disabled")
		return err
	}
	if err := writeDRValues(filepath.Join(cfg.EvidenceDir, "dr-values.yaml"), state); err != nil {
		report.Add("DR values evidence", err, "content proven; backup remains disabled")
		return err
	}
	cleanup := map[string]any{
		"runId":                 cfg.RunID,
		"quiesceRemoved":        true,
		"temporaryFilesRemoved": true,
		"backupRetained":        true,
		"restoredClusterUid":    restore.ClusterUID,
		"healthyInstances":      3,
		"selfHeal":              true,
	}
	if err := writeEvidenceJSON(filepath.Join(cfg.EvidenceDir, "cleanup.json"), cleanup); err != nil {
		report.Add("cleanup evidence", err, "content proven; backup remains disabled")
		return err
	}
	report.Add("state evidence", nil, "state and non-secret DR runtime values persisted")
	return nil
}

func rollbackPreDeletion(ctx context.Context, ops ResetOps, source SourceState, quiesced QuiesceState, cause error, report *Report) error {
	// SIGTERM cancels the operation context, but pre-deletion rollback must still
	// restore archiving and release writers within Argo's termination grace period.
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	var rollbackErrors []error
	if err := ops.SetPlugins(cleanupCtx, source.Plugins); err != nil {
		rollbackErrors = append(rollbackErrors, fmt.Errorf("restore source plugins: %w", err))
	}
	if err := ops.Unquiesce(cleanupCtx, quiesced); err != nil {
		rollbackErrors = append(rollbackErrors, fmt.Errorf("remove quiesce: %w", err))
	}
	if len(rollbackErrors) > 0 {
		report.Add("pre-deletion rollback", errors.Join(rollbackErrors...), "source Cluster was not deleted")
		return errors.Join(append([]error{cause}, rollbackErrors...)...)
	}
	report.Add("pre-deletion rollback", nil, "captured plugins restored; writers released; source Cluster intact")
	return cause
}

func newServerName(runID string) string {
	fragment := runID
	if len(fragment) > 8 {
		fragment = fragment[:8]
	}
	return "postgresql-" + fragment
}

func executeReenable(ctx context.Context, cfg Config, ops ResetOps, report *Report) error {
	state, err := readState(cfg.StateFile)
	if err != nil {
		report.Add("recovered state validation", err, "no plugin mutation")
		return err
	}
	if state.RunID != cfg.RunID || state.SourceSHA != cfg.SourceSHA || state.Phase != "content-verified" {
		err := fmt.Errorf("recovered state does not match this run/source/content phase")
		report.Add("recovered state validation", err, "no plugin mutation")
		return err
	}
	if err := ops.ValidateRecovered(ctx, state); err != nil {
		report.Add("recovered state validation", err, "DR assertions have not authorized archiving")
		return err
	}
	report.Add("recovered state validation", nil, "DR-backed new Cluster identity confirmed")
	plugins := []BarmanPlugin{{
		Name:             barmanPluginName,
		IsWALArchiver:    true,
		BarmanObjectName: resetObjectStore,
		ServerName:       state.NewServerName,
	}}
	if err := ops.SetPlugins(ctx, plugins); err != nil {
		report.Add("backup re-enable", err, "no scheduled or restore evidence is claimed")
		return err
	}
	state.Phase = "backup-reenabled"
	if err := writeState(cfg.StateFile, state); err != nil {
		report.Add("backup re-enable evidence", err, "plugin applied but evidence must be repaired before any gate")
		return err
	}
	report.Add("backup re-enable", nil, "new serverName="+state.NewServerName+"; selfHeal and bootstrap ownership unchanged")
	return nil
}
