package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func repoFile(t *testing.T, parts ...string) string {
	t.Helper()
	all := append([]string{"..", "..", ".."}, parts...)
	raw, err := os.ReadFile(filepath.Join(all...))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestWeeklyScheduleRemainsLoadOnly(t *testing.T) {
	weekly := repoFile(t, ".github", "workflows", "e2e-weekly.yaml")
	if !regexp.MustCompile(`(?m)^\s+default: load$`).MatchString(weekly) {
		t.Fatalf("weekly schedule must stay load-only until activation gates:\n%s", weekly)
	}
	if !strings.Contains(weekly, "reset is implemented but suspended pending manual/scheduled restore proofs") || !strings.Contains(weekly, "recurring chaos is NOT live") {
		t.Fatal("weekly workflow does not record the unmet activation gate")
	}
	reset := repoFile(t, "gitops", "e2e", "argo-workflows", "cronworkflow-nightly-reset.yaml")
	if !strings.Contains(reset, "suspend: true") {
		t.Fatal("reset unexpectedly enabled; activation evidence must be reviewed explicitly")
	}
}

func TestChaosDAGSelectionAndOrdering(t *testing.T) {
	workflow := repoFile(t, "gitops", "e2e", "argo-workflows", "workflowtemplate-e2e-stack.yaml")
	if strings.Count(workflow, "template: k6-run") != 3 {
		t.Fatal("k6 leg count changed")
	}
	loadGuard := `{{workflow.parameters.mode}} == weekly && ({{workflow.parameters.weekly-suite}} == load || {{workflow.parameters.weekly-suite}} == all)`
	if strings.Count(workflow, loadGuard) != 3 {
		t.Fatal("every k6 leg must require weekly-suite load|all")
	}
	for _, scenario := range []string{"cnpg-primary-delete", "keycloak-latency", "nats-outage", "openfga-latency", "server-pod-delete", "negative-control"} {
		if !strings.Contains(workflow, "name: chaos-"+scenario) || !strings.Contains(workflow, "chaos/"+scenario+"/junit.xml") {
			t.Errorf("scenario %s lacks DAG/reporting wiring", scenario)
		}
		if !strings.Contains(workflow, `\"{{workflow.parameters.chaos-scenario}}\" == \"`+scenario+`\"`) {
			t.Errorf("scenario %s selector must quote the substituted value and scenario string", scenario)
		}
	}
	for _, line := range strings.Split(workflow, "\n") {
		if strings.Contains(line, `chaos-scenario}} == \"negative-control\"`) && strings.Contains(line, "chaos-scenario}} == all ||") {
			t.Fatalf("negative control can be selected by all: %s", line)
		}
	}
	for _, dependency := range []string{
		"k6-provisioning-outbox.Succeeded || k6-provisioning-outbox.Skipped",
		"chaos-cnpg-primary-delete.Succeeded || chaos-cnpg-primary-delete.Skipped",
		"chaos-keycloak-latency.Succeeded || chaos-keycloak-latency.Skipped",
		"chaos-nats-outage.Succeeded || chaos-nats-outage.Skipped",
		"chaos-openfga-latency.Succeeded || chaos-openfga-latency.Skipped",
	} {
		if !strings.Contains(workflow, dependency) {
			t.Errorf("missing serialization dependency %s", dependency)
		}
	}
}

func TestNoReleaseOrNightlyChaosSelector(t *testing.T) {
	for _, path := range [][]string{
		{".github", "workflows", "release-e2e.yaml"},
		{".github", "workflows", "e2e-nightly.yaml"},
		{".github", "workflows", "e2e-upgrade.yaml"},
	} {
		content := repoFile(t, path...)
		if strings.Contains(content, "weekly-suite") || strings.Contains(content, "chaos-scenario") {
			t.Fatalf("%s unexpectedly selects chaos", filepath.Join(path...))
		}
	}
}

func TestChaosRBACIsNamespacedAndSecretless(t *testing.T) {
	rbac := repoFile(t, "gitops", "e2e", "argo-workflows", "chaos-rbac.yaml")
	for _, forbidden := range []string{
		"kind: ClusterRole",
		"kind: ClusterRoleBinding",
		`resources: ["secrets"]`,
		`resources: ["nodes"]`,
		`resources: ["namespaces"]`,
		`resources: ["customresourcedefinitions"]`,
		"inari-system",
	} {
		if strings.Contains(rbac, forbidden) {
			t.Fatalf("forbidden RBAC %q", forbidden)
		}
	}
}

func chaosRole(t *testing.T, rbac, name string) string {
	t.Helper()
	var roles []string
	for _, document := range strings.Split(rbac, "\n---\n") {
		if strings.Contains(document, "\nkind: Role\n") &&
			strings.Contains(document, "metadata:\n  name: "+name+"\n  namespace: inari-e2e\n") {
			roles = append(roles, document)
		}
	}
	if len(roles) != 1 {
		t.Fatalf("expected exactly one namespaced Role %q, got %d", name, len(roles))
	}
	return roles[0]
}

func TestChaosCNPGClusterReadIsRoleScopedAndReadOnly(t *testing.T) {
	rbac := repoFile(t, "gitops", "e2e", "argo-workflows", "chaos-rbac.yaml")
	const apiGroup = `apiGroups: ["postgresql.cnpg.io"]`
	const readRule = `apiGroups: ["postgresql.cnpg.io"]
    resources: ["clusters"]
    verbs: ["get", "list", "watch"]`

	if got := strings.Count(rbac, apiGroup); got != 2 {
		t.Errorf("chaos RBAC must contain exactly the distinct driver and runner CNPG rules; got %d API group occurrences", got)
	}
	if strings.Contains(rbac, "clusters.postgresql.cnpg.io/postgresql") {
		t.Error("CNPG API group and resource must remain separate RBAC fields")
	}
	for _, name := range []string{"e2e-chaos-driver", "e2e-chaos-runner"} {
		t.Run(name, func(t *testing.T) {
			role := chaosRole(t, rbac, name)
			if got := strings.Count(role, apiGroup); got != 1 {
				t.Errorf("Role %s must contain exactly one CNPG API group rule, got %d", name, got)
			}
			if !strings.Contains(role, readRule) {
				t.Errorf("Role %s lacks the exact read-only CNPG clusters rule", name)
			}
		})
	}
}

func TestCNPGNativeProbeUsesRunnerIdentity(t *testing.T) {
	engine := repoFile(t, "scripts", "e2e", "chaos", "manifests", "engines", "cnpg-primary-delete.yaml")
	const probe = `          - name: cnpg-cluster-present-eot
            type: k8sProbe
            mode: EOT
            k8sProbe/inputs:
              group: postgresql.cnpg.io
              version: v1
              resource: clusters
              namespace: inari-e2e
              resourceNames: postgresql
              operation: present`
	for _, want := range []string{"chaosServiceAccount: e2e-chaos-runner", probe} {
		if !strings.Contains(engine, want) {
			t.Errorf("CNPG engine does not preserve the native runner probe contract %q:\n%s", want, engine)
		}
	}
}

func TestCNPGTopologyPrerequisite(t *testing.T) {
	platform := repoFile(t, "gitops", "e2e", "env", "platform-config.yaml")
	if !regexp.MustCompile(`(?m)^\s+instances: 3$`).MatchString(platform) {
		t.Fatal("e2e CNPG must have three instances before failover testing")
	}
}
