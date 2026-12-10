package main

import (
	"strings"
	"testing"
)

func validResetEnv() map[string]string {
	return map[string]string{
		"RESET_MODE":         "recover",
		"E2E_RUN_ID":         "12345678-1234-1234-1234-123456789abc",
		"E2E_NAMESPACE":      "inari-e2e",
		"RESET_CONFIRMATION": "RESET-INARI-E2E",
		"RESET_SOURCE_SHA":   "b370b96a10c0afd7dec8447b8f37c9e015ccc380",
		"OUT_DIR":            "/artifacts/out",
		"EVIDENCE_DIR":       "/artifacts/evidence",
		"RESET_STATE_FILE":   "/artifacts/state/state.json",
		"KUBECTL":            "kubectl",
	}
}

func envFor(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfigValidatesExactDestructiveInputs(t *testing.T) {
	cfg, err := loadConfig(envFor(validResetEnv()))
	if err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if cfg.Namespace != "inari-e2e" || cfg.RunID != validResetEnv()["E2E_RUN_ID"] || cfg.Mode != "recover" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadConfigAcceptsRunIDBoundaries(t *testing.T) {
	for _, runID := range []string{"a", strings.Repeat("a", 63)} {
		env := validResetEnv()
		env["E2E_RUN_ID"] = runID
		if _, err := loadConfig(envFor(env)); err != nil {
			t.Errorf("valid run ID length %d rejected: %v", len(runID), err)
		}
	}
}

func TestLoadConfigRejectsUnsafeInputs(t *testing.T) {
	cases := map[string]struct {
		key   string
		value string
		want  string
	}{
		"namespace":       {"E2E_NAMESPACE", "default", "E2E_NAMESPACE"},
		"confirmation":    {"RESET_CONFIRMATION", "yes", "RESET_CONFIRMATION"},
		"run id":          {"E2E_RUN_ID", "UPPER", "E2E_RUN_ID"},
		"trailing hyphen": {"E2E_RUN_ID", "run-", "E2E_RUN_ID"},
		"too long run id": {"E2E_RUN_ID", strings.Repeat("a", 64), "E2E_RUN_ID"},
		"source sha":      {"RESET_SOURCE_SHA", "main", "RESET_SOURCE_SHA"},
		"mode":            {"RESET_MODE", "delete-everything", "RESET_MODE"},
		"out dir":         {"OUT_DIR", "relative", "OUT_DIR"},
		"evidence dir":    {"EVIDENCE_DIR", "relative", "EVIDENCE_DIR"},
		"state file":      {"RESET_STATE_FILE", "relative", "RESET_STATE_FILE"},
		"kubectl nul":     {"KUBECTL", "bad\x00value", "KUBECTL"},
		"missing kubectl": {"KUBECTL", "", "KUBECTL"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := validResetEnv()
			env[tc.key] = tc.value
			_, err := loadConfig(envFor(env))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want substring %q", err, tc.want)
			}
		})
	}
}
