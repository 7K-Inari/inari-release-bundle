package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	resetNamespace     = "inari-e2e"
	resetConfirmation  = "RESET-INARI-E2E"
	resetBackupName    = "e2e-nightly-reset-current"
	resetClusterName   = "postgresql"
	resetFieldManager  = "e2e-nightly-reset"
	resetObjectStore   = "garage-e2e-cnpg"
	barmanPluginName   = "barman-cloud.cloudnative-pg.io"
	defaultSourceSHA40 = 40
)

var (
	resetRunIDPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	resetSHAPattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Config contains non-secret reset inputs. Credentials are never accepted as
// workflow parameters or copied into evidence.
type Config struct {
	Mode         string
	RunID        string
	Namespace    string
	Confirmation string
	SourceSHA    string
	OutDir       string
	EvidenceDir  string
	StateFile    string
	Kubectl      string
}

func loadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		Mode:         getenv("RESET_MODE"),
		RunID:        getenv("E2E_RUN_ID"),
		Namespace:    getenv("E2E_NAMESPACE"),
		Confirmation: getenv("RESET_CONFIRMATION"),
		SourceSHA:    getenv("RESET_SOURCE_SHA"),
		OutDir:       getenv("OUT_DIR"),
		EvidenceDir:  getenv("EVIDENCE_DIR"),
		StateFile:    getenv("RESET_STATE_FILE"),
		Kubectl:      getenv("KUBECTL"),
	}
	if cfg.Mode != "recover" && cfg.Mode != "reenable" {
		return cfg, fmt.Errorf("RESET_MODE must be recover or reenable (got %q)", cfg.Mode)
	}
	if !resetRunIDPattern.MatchString(cfg.RunID) {
		return cfg, fmt.Errorf("E2E_RUN_ID must be a lowercase Kubernetes-safe run id (got %q)", cfg.RunID)
	}
	if cfg.Namespace != resetNamespace {
		return cfg, fmt.Errorf("E2E_NAMESPACE must be %q (got %q)", resetNamespace, cfg.Namespace)
	}
	if cfg.Confirmation != resetConfirmation {
		return cfg, fmt.Errorf("RESET_CONFIRMATION must explicitly confirm the destructive e2e reset")
	}
	if !resetSHAPattern.MatchString(cfg.SourceSHA) {
		return cfg, fmt.Errorf("RESET_SOURCE_SHA must be a full lowercase Git commit SHA (got %q)", cfg.SourceSHA)
	}
	for key, value := range map[string]string{"OUT_DIR": cfg.OutDir, "EVIDENCE_DIR": cfg.EvidenceDir, "RESET_STATE_FILE": cfg.StateFile} {
		if !filepath.IsAbs(value) {
			return cfg, fmt.Errorf("%s must be an absolute path (got %q)", key, value)
		}
	}
	if cfg.Kubectl == "" || strings.ContainsRune(cfg.Kubectl, '\x00') {
		return cfg, fmt.Errorf("KUBECTL must be non-empty and contain no NUL byte")
	}
	if cfg.SourceSHA != "" && len(cfg.SourceSHA) != defaultSourceSHA40 {
		return cfg, fmt.Errorf("RESET_SOURCE_SHA must contain exactly 40 hexadecimal characters")
	}
	return cfg, nil
}
