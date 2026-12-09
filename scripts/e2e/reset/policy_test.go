package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func resetRepoFile(t *testing.T, parts ...string) string {
	t.Helper()
	all := append([]string{"..", "..", ".."}, parts...)
	raw, err := os.ReadFile(filepath.Join(all...))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestE2EPlatformUsesRecoveryOnlyCreationAndAlwaysOnSelfHeal(t *testing.T) {
	platform := resetRepoFile(t, "gitops", "e2e", "env", "platform-config.yaml")
	for _, required := range []string{
		"selfHeal: true",
		"recovery:\n            enabled: true",
		"backupName: e2e-nightly-reset-current",
		"objectStoreName: garage-e2e-cnpg",
		"managedFieldsManagers:",
		"- e2e-nightly-reset",
		"only /spec/plugins",
		"allowNightlyReset: true",
		"keepOnUninstall: false",
		"instances: 3",
	} {
		if !strings.Contains(platform, required) {
			t.Errorf("platform recovery/ownership contract missing %q", required)
		}
	}
	if strings.Contains(platform, "selfHeal: false") {
		t.Fatal("platform self-healing must never be disabled")
	}
	if strings.Contains(platform, "targetImmediate") {
		t.Fatal("static Git recovery must not invent a run-specific targetImmediate")
	}
}

func TestBackupSchedulesAndCredentialsAreFailClosed(t *testing.T) {
	backup := resetRepoFile(t, "gitops", "e2e", "env-extras", "cnpg-backup.yaml")
	for _, required := range []string{
		"kind: ObjectStore",
		"apiVersion: barmancloud.cnpg.io/v1",
		"kind: ScheduledBackup",
		"method: plugin",
		"backupOwnerReference: self",
		"suspend: true",
		"immediate: false",
		"name: e2e-nightly-reset-schedule",
	} {
		if !strings.Contains(backup, required) {
			t.Errorf("backup configuration missing %q", required)
		}
	}
	credentials := resetRepoFile(t, "gitops", "e2e", "env-extras", "cnpg-backup-credentials.yaml")
	for _, required := range []string{"kind: ExternalSecret", "key: inari-e2e/cnpg-backup", "property: access-key-id", "property: secret-access-key"} {
		if !strings.Contains(credentials, required) {
			t.Errorf("backup ExternalSecret missing %q", required)
		}
	}
	for _, forbidden := range []string{"kind: Secret\n", "stringData:", "data:\n    ACCESS_", "argo-workflows-s3-credentials"} {
		if strings.Contains(credentials+backup, forbidden) {
			t.Errorf("backup configuration contains forbidden plaintext/reused credential %q", forbidden)
		}
	}
}

func TestResetRemainsSuspendedAndNamespaced(t *testing.T) {
	cron := resetRepoFile(t, "gitops", "e2e", "argo-workflows", "cronworkflow-nightly-reset.yaml")
	if !regexp.MustCompile(`(?m)^\s+suspend: true$`).MatchString(cron) {
		t.Fatal("nightly reset must remain suspended")
	}
	if !strings.Contains(cron, "workflowTemplateRef:") || !strings.Contains(cron, "name: e2e-nightly-reset") {
		t.Fatal("nightly reset must invoke the reviewed WorkflowTemplate")
	}
	rbac := resetRepoFile(t, "gitops", "e2e", "argo-workflows", "reset-rbac.yaml")
	for _, forbidden := range []string{"kind: ClusterRole", "kind: ClusterRoleBinding", `resources: ["secrets"]`, "resourceNames: [\"e2e-env-lock\"]"} {
		if strings.Contains(rbac, forbidden) {
			t.Errorf("reset RBAC contains forbidden grant %q", forbidden)
		}
	}
	for _, required := range []string{"name: e2e-nightly-reset", `resourceNames: ["postgresql"]`, `resourceNames: ["e2e-nightly-reset-current"]`, `resourceNames: ["inari-e2e-platform-config"]`, `verbs: ["get"]`} {
		if !strings.Contains(rbac, required) {
			t.Errorf("reset RBAC missing least-privilege rule %q", required)
		}
	}
}
