#!/usr/bin/env bash
# Static fail-closed policy for every bundle E2E entrypoint.
set -euo pipefail
cd "$(dirname "$0")/../.."

failures=0
check() {
  local name=$1
  shift
  if "$@"; then
    echo "ok: $name"
  else
    echo "FAIL: $name" >&2
    failures=$((failures + 1))
  fi
}
not_in() { ! grep -Eq "$1" "$2"; }

check "shared candidate workflow exists" test -f .github/workflows/e2e-candidate.yaml
check "release gate uses shared candidate workflow" grep -q 'e2e-candidate.yaml' .github/workflows/release-e2e.yaml
check "nightly uses shared candidate workflow" grep -q 'e2e-candidate.yaml' .github/workflows/e2e-nightly.yaml
check "weekly uses shared candidate workflow" grep -q 'e2e-candidate.yaml' .github/workflows/e2e-weekly.yaml
check "candidate workflow records Argo UID and S3 prefix" grep -q 'wf-uid' .github/workflows/e2e-candidate.yaml
check "Argo enriches candidate evidence with submission metadata" grep -q 'runContext.argo' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "release gate has no edge mode" not_in 'options:.*edge|default: edge|mode=edge|server-image=edge|server-src-ref=main' .github/workflows/release-e2e.yaml
check "release gate never uses pull_request_target" not_in 'pull_request_target' .github/workflows/release-e2e.yaml
check "nightly has no floating component source or image" not_in 'ref: main|server-image=edge|console-image=edge|agent-image=edge|server-src-ref=main' .github/workflows/e2e-nightly.yaml
check "edge publication no longer submits E2E" not_in 'e2e-trigger|argo submit|server-image=edge' .github/workflows/edge.yml

check "Argo requires candidate evidence" grep -q 'name: candidate-json' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "Argo has immutable digest parameters" grep -q 'name: server-image-digest' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "Argo has exact agent chart digest" grep -q 'name: agent-chart-digest' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "Argo has no edge mode" not_in '"edge"|value: edge' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "Argo has no floating main candidate" not_in 'value: main' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "Argo has no agent edge/latest chart fallback" not_in 'AGENT_CHART_VERSION_EDGE|latest published chart|VERSION_ARGS:-latest' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "Argo has no ReportPortal integration" not_in '[Rr]eport[Pp]ortal|REPORTPORTAL|reportportal|RP_API_KEY|RP_ENDPOINT' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "ReportPortal ExternalSecret removed" test ! -e gitops/e2e/argo-workflows/reportportal-importer-secret.yaml
check "old nightly CronWorkflow removed" test ! -e gitops/e2e/argo-workflows/cronworkflow-nightly.yaml
check "old weekly CronWorkflow removed" test ! -e gitops/e2e/argo-workflows/cronworkflow-weekly.yaml
check "old upgrade CronWorkflow removed" test ! -e gitops/e2e/argo-workflows/cronworkflow-upgrade.yaml

check "console provisioner has no edge fallback" not_in 'envOr\("CONSOLE_BUNDLE_TAG", "edge"\)' scripts/e2e/stack/suite/provision.go
check "tunnel accepts immutable source images" grep -q 'KUBEPROXY_SOURCE_IMAGE' scripts/e2e/kubectl/kubectl-tunnel.sh
check "tunnel requires explicit source-build opt-in" grep -q 'ALLOW_SOURCE_BUILD' scripts/e2e/kubectl/kubectl-tunnel.sh
check "server env has immutable chart bootstrap" grep -q 'targetRevision: inari-server-v' gitops/e2e/env/inari-server.yaml
check "server env has no edge bootstrap image" not_in 'tag: edge' gitops/e2e/env/inari-server.yaml
check "console env has no main/edge bootstrap candidate" not_in 'targetRevision: main|tag: edge' gitops/e2e/env/inari-console.yaml

if (( failures > 0 )); then
  echo "$failures E2E RC policy check(s) failed" >&2
  exit 1
fi
echo "all E2E RC policy checks passed"
