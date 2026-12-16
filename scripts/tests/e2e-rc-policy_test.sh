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
release_package_block() { sed -n '/- name: Package chart/,/- name: Verify package version matches manifest/p' .github/workflows/release.yaml; }
release_shared_package() { release_package_block | grep -Fq 'scripts/rc-candidate.sh package'; }
release_package_exact_commit() { release_package_block | grep -Fq -- '--bundle-ref "$GITHUB_SHA"'; }
package_provenance_annotations() {
  local chart
  for chart in inari-platform inari-server inari-console inari-platform-graphs; do
    grep -Fqx '  inari.io/package-provenance: "exact-source-deterministic-v1"' "charts/$chart/Chart.yaml" || return 1
  done
}
server_image_pin() {
  grep -Eq '^            tag: "[0-9]+\.[0-9]+\.[0-9]+@sha256:[0-9a-f]{64}"[[:space:]]*$' "$1"
}
not_server_image_pin() { ! server_image_pin "$1"; }
apischema_go_runner() {
  local image
  image="$(awk '
    /^    - name: apischema$/ { found = 1 }
    found && $0 !~ /^    - name: apischema$/ && /^    - name: / { exit }
    found && /^        image: / { sub(/^        image: /, ""); print }
  ' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml)"
  [ "$image" = 'golang:1.27.0-bookworm@sha256:ded31c68586d2e49e760acc2e65a884b23d032e9bbbed0ae0c55abd3fcaf4452' ]
}
unpinned_server_fixture() {
  local prefix=$1
  local output=$2
  awk -v prefix="$prefix" '
    /^            tag: "/ {
      print prefix
      print "            tag: \"4.1.0\""
      next
    }
    { print }
  ' gitops/e2e/env/inari-server.yaml > "$output"
}
openbao_server() { grep -Fq 'addr: "http://openbao.openbao.svc.cluster.local:8200"' "$1" && not_in 'vault.int.7kgroup.org' "$1"; }
upgrade_digest_validation_block() {
  sed -n '/- name: Validate immutable previous-stable upgrade images/,/- name: Resolve and record one immutable candidate/p' .github/workflows/e2e-candidate.yaml
}
diagnostics_block() {
  sed -n '/- name: Collect failed Argo diagnostics/,/- name: Candidate gate result/p' .github/workflows/e2e-candidate.yaml
}
diagnostics_logs_and_artifacts() {
  local block
  block="$(diagnostics_block)"
  grep -Fq 'argo get -n inari-e2e "$WF" -o json' <<< "$block" &&
    grep -Fq 'RUNNER_TEMP/argo-workflow-full.json' <<< "$block" &&
    grep -Fq 'python3 control-diagnostics/scripts/e2e/extract_argo_diagnostics.py --input "$RUNNER_TEMP/argo-workflow-full.json" --output "$DIAG_ROOT/workflow-reduced.json"' <<< "$block" &&
    grep -Fq 'argo logs -n inari-e2e "$WF" "$node_id" -c main --no-color --timestamps' <<< "$block" &&
    grep -Fq 'templateName == "exit-handler"' <<< "$block" &&
    grep -Fq 'argo cp -n inari-e2e "$WF"' <<< "$block" &&
    grep -Fq -- '--artifact-name "$artifact_name"' <<< "$block" &&
    grep -Fq 'run-outcome-junit' <<< "$block" &&
    grep -Fq 'candidate-json' <<< "$block" &&
    ! grep -Eq 'aws s3|s3api|mc cp|kubectl' <<< "$block"
}
diagnostics_upload_policy() {
  local block
  block="$(diagnostics_block)"
  grep -Fq 'argo-diagnostics-${{ github.run_id }}-${{ github.run_attempt }}' <<< "$block" &&
    grep -Fq 'if-no-files-found: error' <<< "$block" &&
    grep -Fq 'retention-days: 14' <<< "$block" &&
    grep -Fq 'collection_failed=1' <<< "$block"
}
diagnostics_sanitization_policy() {
  local block sanitize upload
  block="$(diagnostics_block)"
  sanitize="$(grep -nF 'name: Sanitize Argo diagnostics' .github/workflows/e2e-candidate.yaml | cut -d: -f1)"
  upload="$(grep -nF 'name: Upload Argo diagnostics' .github/workflows/e2e-candidate.yaml | cut -d: -f1)"
  [ -n "$sanitize" ] && [ -n "$upload" ] && [ "$sanitize" -lt "$upload" ] &&
    grep -Fq 'python3 control-diagnostics/scripts/e2e/sanitize_diagnostics.py --input "$DIAG_ROOT" --output "$SANITIZED_ROOT"' <<< "$block" &&
    grep -Fq 'path: argo-diagnostics-sanitized/' <<< "$block" &&
    grep -Fq 'sanitization-status.txt' <<< "$block" &&
    grep -Fq 'filesRejected' <<< "$block" &&
    ! grep -Fq 'path: argo-diagnostics/' <<< "$block"
}
diagnostics_control_checkout() {
  local block checkout sanitize fixture
  block="$(diagnostics_block)"
  checkout="$(grep -nF 'path: control-diagnostics' .github/workflows/e2e-candidate.yaml | head -1 | cut -d: -f1)"
  sanitize="$(grep -nF 'name: Sanitize Argo diagnostics' .github/workflows/e2e-candidate.yaml | cut -d: -f1)"
  [ -n "$checkout" ] && [ -n "$sanitize" ] && [ "$checkout" -lt "$sanitize" ] &&
    grep -Fq 'ref: ${{ github.sha }}' .github/workflows/e2e-candidate.yaml &&
    grep -Fq 'python3 control-diagnostics/scripts/e2e/sanitize_diagnostics.py --input "$DIAG_ROOT" --output "$SANITIZED_ROOT"' <<< "$block" || return 1

  fixture=$(mktemp -d "$server_fixture_dir/control.XXXXXX")
  mkdir -p "$fixture/selected/scripts/e2e" "$fixture/selected/control-diagnostics/scripts/e2e" "$fixture/raw"
  cp scripts/e2e/sanitize_diagnostics.py "$fixture/selected/control-diagnostics/scripts/e2e/"
  [ ! -e "$fixture/selected/scripts/e2e/sanitize_diagnostics.py" ] || return 1
  printf 'HA(b): failed\nAuthorization: Bearer selected-bundle-secret\n' > "$fixture/raw/ginkgo.log"
  (cd "$fixture/selected" && python3 control-diagnostics/scripts/e2e/sanitize_diagnostics.py --input "$fixture/raw" --output "$fixture/out") || return 1
  ! grep -R -F -q 'selected-bundle-secret' "$fixture/out" &&
    grep -Fq 'HA(b): failed' "$fixture/out/ginkgo.log"
}
diagnostics_step_block() {
  awk -v id="$1" '
    $0 ~ "^        id: " id "$" { found = 1 }
    found && $0 ~ "^      - name: " { exit }
    found { print }
  ' .github/workflows/e2e-candidate.yaml
}
diagnostics_step_semantics() {
  local execution=$1 step=$2 block
  block="$(diagnostics_step_block "$step")"
  if [ "$execution" = success ]; then
    echo 'success success'
  elif grep -Fq 'continue-on-error: true' <<< "$block"; then
    echo 'failure success'
  else
    echo 'failure failure'
  fi
}
candidate_gate_run() {
  sed -n '/- name: Candidate gate result/,/^  result:/p' .github/workflows/e2e-candidate.yaml |
    sed -n '/run: |/,/^  result:/p' | sed '1d;$d' | sed 's/^          //'
}
diagnostics_submit_conclusion() {
  local argo_rc=$1 collection_execution=$2 sanitize_execution=$3 upload_execution=$4
  local job=success step execution outcome conclusion gate_run
  for step in diagnostics sanitize upload-diagnostics; do
    case "$step" in
      diagnostics) execution=$collection_execution ;;
      sanitize) execution=$sanitize_execution ;;
      upload-diagnostics) execution=$upload_execution ;;
    esac
    read -r outcome conclusion < <(diagnostics_step_semantics "$execution" "$step")
    [ "$conclusion" = success ] || job=failure
  done
  if [ "$job" = failure ]; then return 2; fi
  gate_run="$(candidate_gate_run)"
  RC=$argo_rc bash -c "$gate_run"
}
diagnostics_output_parameter_policy() {
  local template=gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
  grep -Fq 'name: diagnostics-summary' "$template" &&
    grep -Fq 'path: /artifacts/out/diagnostics-summary.json' "$template" &&
    grep -Fq 'valueFrom:' "$template" &&
    grep -Fq 'python3 /work/scripts/e2e/argo_diagnostics_summary.py' "$template" &&
    grep -Fq 'python3 control-diagnostics/scripts/e2e/extract_argo_diagnostics.py --input "$RUNNER_TEMP/argo-workflow-full.json" --output "$DIAG_ROOT/workflow-reduced.json"' .github/workflows/e2e-candidate.yaml &&
    ! grep -Fq '> "$DIAG_ROOT/workflow.json"' .github/workflows/e2e-candidate.yaml &&
    grep -Fq 'node.get("templateName") != "exit-handler"' scripts/e2e/extract_argo_diagnostics.py &&
    grep -Fq 'conflicting-summary' scripts/e2e/extract_argo_diagnostics.py
}
diagnostics_onexit_mount_policy() {
  local template=gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
  awk '
    /^    - name: exit-handler$/ { found = 1 }
    found && /^      script:$/ { script = 1 }
    script && /volumeMounts:/ { mounted = 1; exit }
    END { exit !(found && script && mounted) }
  ' "$template" &&
    grep -Fq 'generatorExitCode' "$template" &&
    grep -Fq 'pythonAvailable' "$template" &&
    grep -Fq 'scriptAvailable' "$template" &&
    grep -Fq 'junitDirectoryAvailable' "$template" &&
    grep -Fq 'outputDirectoryAvailable' "$template" &&
    grep -Fq 'outputDirectoryWritable' "$template" &&
    grep -Fq 'errorClass' "$template" &&
    grep -Fq 'failedSpecEvidence: false' "$template"
}
diagnostics_collection_fixture() {
  local fixture
  fixture=$(mktemp -d "$server_fixture_dir/collection.XXXXXX")
  mkdir -p "$fixture/bin" "$fixture/runner" "$fixture/control-diagnostics/scripts/e2e"
  cp scripts/e2e/extract_argo_diagnostics.py scripts/e2e/sanitize_diagnostics.py "$fixture/control-diagnostics/scripts/e2e/"
  awk '/- name: Collect failed Argo diagnostics$/{found=1} found && /^        run: \|$/{run=1;next} run && /^      - name: Sanitize Argo diagnostics$/{exit} run {sub(/^          /, ""); print}' .github/workflows/e2e-candidate.yaml > "$fixture/collect.sh"
  cat > "$fixture/workflow.json" <<'JSON'
{"metadata":{"name":"wf","uid":"uid-1"},"status":{"phase":"Failed","outputs":{"parameters":[]},"nodes":{"wf-ginkgo-123":{"id":"wf-ginkgo-123","type":"Pod","phase":"Failed","templateName":"ginkgo","outputs":{"artifacts":[{"name":"junit"}]}},"wf-exit-456":{"id":"wf-exit-456","type":"Pod","phase":"Succeeded","templateName":"exit-handler","outputs":{"parameters":[{"name":"diagnostics-summary","value":"{\"schemaVersion\":1,\"runId\":\"uid-1\",\"runOutcome\":\"Failed\",\"candidateId\":\"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\",\"lockHash\":\"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\",\"suites\":[],\"failedTests\":[],\"truncated\":false,\"omittedFailures\":0,\"omittedSuites\":0}"}],"artifacts":[{"name":"run-outcome-junit"},{"name":"manifest"},{"name":"candidate-json"}]}}}}}
JSON
  cat > "$fixture/bin/argo" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$FAKE_ARGO_CALLS"
command=$1
shift
case "$command" in
  get) cat "$FAKE_WORKFLOW_JSON" ;;
  logs) echo "native log for $4" ;;
  cp)
    output=$4
    artifact=$8
    mkdir -p "$output"
    printf '<testsuite name="%s"/>\n' "$artifact" > "$output/$artifact.xml"
    ;;
  *) exit 2 ;;
esac
SH
  chmod 700 "$fixture/bin/argo"
  export FAKE_ARGO_CALLS="$fixture/calls.log" FAKE_WORKFLOW_JSON="$fixture/workflow.json"
  (cd "$fixture" && PATH="$fixture/bin:$PATH" RUNNER_TEMP="$fixture/runner" WF=wf DIAG_ROOT="$fixture/out" bash "$fixture/collect.sh") || return 1
  [ -s "$fixture/out/workflow-reduced.json" ] || return 1
  [ ! -e "$fixture/out/workflow.json" ] || return 1
  grep -q '^collection_failed=0$' "$fixture/out/collection-status.txt" || return 1
  grep -q '^nodes_collected=2$' "$fixture/out/collection-status.txt" || return 1
  grep -q '^diagnostics_summary_present=true$' "$fixture/out/collection-status.txt" || return 1
  [ "$(grep -c '^logs ' "$fixture/calls.log")" -eq 2 ] || return 1
  [ "$(grep -c '^cp ' "$fixture/calls.log")" -eq 4 ] || return 1
  [ ! -e "$fixture/out/collection-errors.log" ] || return 1
}
diagnostics_non_gating_policy() {
  local block gate
  block="$(diagnostics_block)"
  gate="$(sed -n '/- name: Candidate gate result/,/^  result:/p' .github/workflows/e2e-candidate.yaml)"
  [ "$(grep -c 'continue-on-error: true' <<< "$block")" -ge 3 ] &&
    grep -Fq 'steps.diagnostics.outcome' <<< "$block" &&
    grep -Fq 'steps.sanitize.outcome' <<< "$block" &&
    grep -Fq 'steps.upload-diagnostics.outcome' <<< "$block" &&
    grep -Fq '::warning::Diagnostics degraded' <<< "$block" &&
    ! grep -Fq 'steps.diagnostics.conclusion' <<< "$block" &&
    ! grep -Fq 'steps.sanitize.conclusion' <<< "$block" &&
    ! grep -Fq 'DIAGNOSTICS_RESULT' <<< "$gate" &&
    ! grep -Fq 'SANITIZE_RESULT' <<< "$gate" &&
    grep -Fq 'exit "${RC:-1}"' <<< "$gate"
}
diagnostics_submit_semantics() {
  local rc fixture
  rc=0
  diagnostics_submit_conclusion 0 failure success success || rc=$?
  [ "$rc" -eq 0 ] || return 1

  fixture=$(mktemp -d "$server_fixture_dir/non-gating.XXXXXX")
  printf 'HA(b): failed\n' > "$fixture/ginkgo.log"
  printf '\000\377' > "$fixture/rejected.bin"
  rc=0
  python3 scripts/e2e/sanitize_diagnostics.py --input "$fixture" --output "$fixture-out" || rc=$?
  [ "$rc" -eq 1 ] && [ -s "$fixture-out/ginkgo.log" ] && [ ! -e "$fixture-out/rejected.bin" ] || return 1
  rc=0
  diagnostics_submit_conclusion 0 success failure success || rc=$?
  [ "$rc" -eq 0 ] || return 1

  rc=0
  diagnostics_submit_conclusion 1 success success success || rc=$?
  [ "$rc" -eq 1 ] || return 1
  rc=0
  diagnostics_submit_conclusion 0 success success success || rc=$?
  [ "$rc" -eq 0 ]
}
upgrade_digest_validation() {
  local block
  block="$(upgrade_digest_validation_block)"
  grep -Fq "if: inputs.mode == 'upgrade'" <<< "$block" &&
    grep -Fq '[[ "$expected" =~ $digest ]]' <<< "$block" &&
    grep -Fq 'actual=$(oras resolve "$repository:$tag")' <<< "$block" &&
    grep -Fq '[ "$actual" = "$expected" ]' <<< "$block"
}
upgrade_digest_wiring() {
  local component=$1 uppercase=${1^^}
  grep -Fq "previous-${component}-image-digest:" .github/workflows/e2e-upgrade.yaml &&
    grep -Fq "upgrade-from-${component}-image-digest: \${{ inputs.previous-${component}-image-digest }}" .github/workflows/e2e-upgrade.yaml &&
    grep -Fq "upgrade-from-${component}-image-digest:" .github/workflows/e2e-candidate.yaml &&
    grep -Fq "UPGRADE_FROM_${uppercase}_IMAGE_DIGEST: \${{ inputs.upgrade-from-${component}-image-digest }}" .github/workflows/e2e-candidate.yaml &&
    grep -Fq "upgrade-from-${component}-image-digest=\$UPGRADE_FROM_${uppercase}_IMAGE_DIGEST" .github/workflows/e2e-candidate.yaml &&
    upgrade_digest_validation_block | grep -Fq "validate_previous ${component} ghcr.io/7k-inari/" &&
    grep -Fq -- "- name: upgrade-from-${component}-image-digest" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml &&
    grep -Fq "name: UPGRADE_FROM_${uppercase}_IMAGE_DIGEST" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml &&
    grep -Fq "previous ${component} image digest must be sha256" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml &&
    grep -Fq -- "- name: prev-${component}-image-digest" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml &&
    grep -Fq "value: \"{{tasks.resolve-previous.outputs.parameters.prev-${component}-image-digest}}\"" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
}
runner_rbac() { sed -n '22,98p' gitops/e2e/argo-workflows/rbac.yaml | grep -Fq "$1"; }
runner_agent_rbac() { sed -n '480,530p' gitops/e2e/argo-workflows/rbac.yaml | grep -Fq "$1"; }
runner_rollout_rbac() {
  sed -n '68,82p' gitops/e2e/argo-workflows/rbac.yaml | grep -Fq 'resourceNames: ["inari-server"]' &&
    sed -n '68,82p' gitops/e2e/argo-workflows/rbac.yaml | grep -Fq 'verbs: ["patch"]'
}
agent_args_reset() {
  grep -Fq '"args":["--health-probe-bind-address=:8081","--metrics-bind-address=:8080"]' "$1" &&
    grep -Fq -- '--type=strategic' "$1"
}
app_token_block() {
  awk '
    /^      - name: Generate GitHub App installation token$/ { found = 1 }
    found && printed && /^      - / { exit }
    found { print; printed = 1 }
  ' "$1"
}
common_app_token_policy() {
  local block
  block="$(app_token_block "$1")"
  [ -n "$block" ] &&
    grep -Fq 'id: app-token' <<< "$block" &&
    grep -Fq 'uses: actions/create-github-app-token@f418cff399f7aef4c2f0ad47e25ca7a6abbdd6fc # v3.4.0' <<< "$block" &&
    grep -Fq 'app-id: ${{ vars.RELEASE_PLEASE_APP_ID }}' <<< "$block" &&
    grep -Fq 'private-key: ${{ secrets.RELEASE_PLEASE_APP_PRIVATE_KEY }}' <<< "$block" &&
    grep -Fq 'owner: 7K-Inari' <<< "$block" &&
    grep -Fq 'repositories: inari-release-bundle' <<< "$block" &&
    grep -Fq 'skip-token-revoke: false' <<< "$block"
}
release_pr_app_token_permissions() {
  local block
  block="$(app_token_block "$1")"
  common_app_token_policy "$1" &&
    grep -Fq 'permission-metadata: read' <<< "$block" &&
    grep -Fq 'permission-contents: write' <<< "$block" &&
    grep -Fq 'permission-pull-requests: write' <<< "$block" &&
    grep -Fq 'permission-issues: write' <<< "$block" &&
    [ "$(grep -c '^          permission-' <<< "$block" || true)" -eq 4 ]
}
chart_sync_app_token_permissions() {
  local block
  block="$(app_token_block "$1")"
  common_app_token_policy "$1" &&
    grep -Fq 'permission-metadata: read' <<< "$block" &&
    grep -Fq 'permission-contents: write' <<< "$block" &&
    [ "$(grep -c '^          permission-' <<< "$block" || true)" -eq 2 ]
}
release_pr_app_token_order() {
  local file=.github/workflows/release-please.yml
  local gate token rp steps
  gate="$(grep -nF 'name: Skip on release merges' "$file" | cut -d: -f1)"
  token="$(grep -nF 'name: Generate GitHub App installation token' "$file" | cut -d: -f1)"
  rp="$(grep -nF 'uses: googleapis/release-please-action@' "$file" | cut -d: -f1)"
  [ -n "$gate" ] && [ -n "$token" ] && [ -n "$rp" ] &&
    [ "$gate" -lt "$token" ] && [ "$token" -lt "$rp" ] || return 1
  steps="$(sed -n "${token},${rp}p" "$file" | grep -c '^      - ' || true)"
  [ "$steps" -eq 2 ] &&
    [ "$(grep -Fc "if: steps.gate.outputs.skip != 'true'" "$file" || true)" -eq 2 ]
}
chart_sync_app_token_order() {
  local file=.github/workflows/chart-sync.yml
  local first token checkout steps
  first="$(awk '/^      - / { print NR; exit }' "$file")"
  token="$(grep -nF 'name: Generate GitHub App installation token' "$file" | cut -d: -f1)"
  checkout="$(grep -nF 'uses: actions/checkout@' "$file" | cut -d: -f1)"
  [ -n "$first" ] && [ -n "$token" ] && [ -n "$checkout" ] &&
    [ "$first" -eq "$token" ] && [ "$token" -lt "$checkout" ] || return 1
  steps="$(sed -n "${token},${checkout}p" "$file" | grep -c '^      - ' || true)"
  [ "$steps" -eq 2 ] && grep -Fq 'ref: main' "$file"
}
release_pr_initial_checkout_unchanged() {
  local before_gate
  before_gate="$(sed -n '1,/name: Skip on release merges/p' .github/workflows/release-please.yml)"
  grep -Fq 'uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7' <<< "$before_gate" &&
    ! grep -Eq 'token:|app-token|RELEASE_PLEASE_TOKEN' <<< "$before_gate"
}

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
check "Argo omits the removed scaffold directory variable" not_in 'INARI_SCAFFOLD_TEMPLATE_DIR' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "local provisioner omits the removed scaffold directory variable" not_in 'INARI_SCAFFOLD_TEMPLATE_DIR' scripts/e2e/stack/suite/provision.go
check "HA Argo config uses the trusted-source file and writable cache" bash -c 'grep -q 'INARI_TRUSTED_SOURCES_FILE' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml && grep -q 'INARI_SCAFFOLD_TEMPLATE_CACHE_DIR' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml'
check "HA local config uses the trusted-source file and writable cache" bash -c 'grep -q 'INARI_TRUSTED_SOURCES_FILE' scripts/e2e/stack/suite/provision.go && grep -q 'INARI_SCAFFOLD_TEMPLATE_CACHE_DIR' scripts/e2e/stack/suite/provision.go'
check "HA scaffold run uses the canonical source-qualified route" grep -q 'templates/e2e/go-service/runs' scripts/e2e/stack/internal/inariapi/inariapi.go
check "E2E template index is digest-pinned" grep -Eq 'indexRef: ghcr.io/7k-inari/e2e-templates/index@sha256:[a-f0-9]{64}' scripts/e2e/stack/testdata/trusted-sources-e2e.yaml
check "API schema export creates its output directory" grep -q 'mkdir -p /srv/dist /srv/e2e /artifacts/out' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "apischema script uses the required digest-pinned Go 1.27 runner" apischema_go_runner
check "agent chart download retries only its immutable blob" grep -q 'for attempt in 1 2 3 4' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "agent checksum strips the OCI digest algorithm prefix" grep -Fq 'layer_sha=${layer_digest#sha256:}' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "agent ESO assertion allows the cold-start budget" grep -Fq '"600s", "externalsecret/inari-agent-oidc-client"' scripts/e2e/stack/suite/cluster.go
check "suite accepts the Argo HA boolean" grep -Fq 'case "1", "true":' scripts/e2e/stack/suite/env.go
check "newEnv uses the shared HA parser" grep -Fq 'HA:            haEnabled()' scripts/e2e/stack/suite/env.go
check "HA PDB assertion tolerates transient API reads" grep -Fq 'HA(c): PodDisruptionBudget present at replicaCount=2' scripts/e2e/stack/suite/disruption.go
check "e2e runner can read PodDisruptionBudgets" runner_rbac 'resources: ["poddisruptionbudgets"]'
check "HA lease check uses a quiet-window baseline" grep -Fq 'beforeLeaseAcquisitions := leaseAcquisitionCounts(serverLogs(t, e))' scripts/e2e/stack/suite/disruption.go
check "HA agent operations use the handoff namespace" not_in '"inari-system"' scripts/e2e/stack/suite/disruption.go
check "HA leader election avoids chart re-resolution" not_in 'e.AgentChartDir' scripts/e2e/stack/suite/disruption.go
check "HA leader election is enabled directly" grep -Fq '"--leader-elect"' scripts/e2e/stack/suite/disruption.go
check "runner can restart only the server Deployment" runner_rollout_rbac
check "runner can disrupt agent pods" runner_agent_rbac 'resources: ["pods"]'
check "runner can patch agent deployment" runner_agent_rbac 'resources: ["deployments"]'
check "runner can scale agent deployment" runner_agent_rbac 'resources: ["deployments/scale"]'
check "runner can read agent leases" runner_agent_rbac 'resources: ["leases"]'
check "HA resets agent arguments declaratively" agent_args_reset scripts/e2e/stack/suite/disruption.go
check "agent ensure resets leader arguments before Helm" agent_args_reset gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "agent ensure restores replicas after interrupted HA" grep -Fq '{"spec":{"replicas":1,"template":{"spec":{"containers":[{"name":"manager","args":' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "HA traffic sampler wait covers HTTP latency" grep -Fq '10*time.Minute, 3*time.Second' scripts/e2e/stack/suite/disruption.go
check "seed converges the Keycloak plan-limits attribute" grep -q 'EnsureOrganizationPlanLimits' scripts/e2e/seed/main.go
check "chart lint accepts release-please comment spacing" grep -q 'lint-conf: lintconf.yaml' ct.yaml
check "chart lint keeps release-please version markers valid" grep -q 'min-spaces-from-content: 1' lintconf.yaml
check "tunnel accepts immutable source images" grep -q 'KUBEPROXY_SOURCE_IMAGE' scripts/e2e/kubectl/kubectl-tunnel.sh
check "tunnel requires explicit source-build opt-in" grep -q 'ALLOW_SOURCE_BUILD' scripts/e2e/kubectl/kubectl-tunnel.sh
check "server env has immutable chart bootstrap" grep -q 'targetRevision: inari-server-v' gitops/e2e/env/inari-server.yaml
check "server env uses reachable OpenBao DNS" openbao_server gitops/e2e/env/inari-server.yaml
check "Argo env-prep uses reachable OpenBao DNS" openbao_server gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "server env pins stable semantic version and digest" server_image_pin gitops/e2e/env/inari-server.yaml
check "server env has no edge bootstrap image" not_in 'tag: edge' gitops/e2e/env/inari-server.yaml
server_fixture_dir=$(mktemp -d)
trap 'rm -rf -- "$server_fixture_dir"' EXIT
fixture_pin='4.1.5@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
unpinned_server_fixture "            # tag: \"$fixture_pin\"" "$server_fixture_dir/commented.yaml"
check "server env rejects a commented pin with unpinned active image" not_server_image_pin "$server_fixture_dir/commented.yaml"
unpinned_server_fixture "            not-tag: \"$fixture_pin\"" "$server_fixture_dir/not-tag.yaml"
check "server env rejects an unrelated key with unpinned active image" not_server_image_pin "$server_fixture_dir/not-tag.yaml"
check "console env has no main/edge bootstrap candidate" not_in 'targetRevision: main|tag: edge' gitops/e2e/env/inari-console.yaml
check "console env pins stable semantic version and digest" grep -Eq '^          tag: "[0-9]+\.[0-9]+\.[0-9]+@sha256:[0-9a-f]{64}"[[:space:]]*$' gitops/e2e/env/inari-console.yaml

check "RC candidates declare stable component channel" grep -q 'componentChannel: "stable"' scripts/rc-candidate.mjs
check "Argo independently requires stable components" grep -q 'componentChannel == "stable"' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "chart sync accepts stable component versions only" grep -q 'components never emit RCs' scripts/chart-sync-bump.sh
check "chart-sync dispatch inputs arrive through the environment" grep -q 'RAW_VERSION:' .github/workflows/chart-sync.yml
check "chart-sync accepts exact stable agent repair" grep -q 'inari-server|inari-console|inari-agent)' .github/workflows/chart-sync.yml
check "active RC sync regenerates the complete stable lock" grep -q 'scripts/rc-candidate.sh lock' .github/workflows/chart-sync.yml
check "chart-sync commits every chart annotation with pins and lock" grep -q 'git add charts/inari-server/Chart.yaml charts/inari-console/Chart.yaml charts/inari-platform/Chart.yaml charts/inari-platform-graphs/Chart.yaml' .github/workflows/chart-sync.yml
check "chart-sync aborts instead of overwriting a moved main" grep -q 'main moved during chart sync' .github/workflows/chart-sync.yml
check "chart-sync resolves before its sole commit/push step" bash -c 'refresh=$(grep -n "Refresh active RC lock" .github/workflows/chart-sync.yml | cut -d: -f1); commit=$(grep -n "Commit and push atomically" .github/workflows/chart-sync.yml | cut -d: -f1); pushes=$(grep -c "git push origin HEAD:main" .github/workflows/chart-sync.yml); [ -n "$refresh" ] && [ -n "$commit" ] && [ "$refresh" -lt "$commit" ] && [ "$pushes" -eq 1 ]'
check "scheduled reruns recover the first candidate artifact" grep -q 'rc-candidate-${GITHUB_RUN_ID}-1' .github/workflows/e2e-candidate.yaml
check "scheduled reruns pin the recorded bundle tag" grep -q -- '--bundle-tag "$previous_tag"' .github/workflows/e2e-candidate.yaml
check "invalid release channels reach fail-closed resolver after supersession" grep -q 'channel=invalid' .github/workflows/release-e2e.yaml
check "stable Release PRs classify green-RC promotion explicitly" grep -q 'promotion-receipt=rc-promotion.lock.json' .github/workflows/release-e2e.yaml
check "completed promotion receipts permit later ordinary stable releases" grep -q 'promotion_complete=true' .github/workflows/release-e2e.yaml
check "shared resolver receives the reviewed promotion receipt" grep -q -- '--promotion-receipt "$PROMOTION_RECEIPT"' .github/workflows/e2e-candidate.yaml
check "stable channel preserves green lock provenance" not_in 'candidate-lock-hash.*""' scripts/rc-candidate.mjs
check "stale Argo runs stop before candidate resolution" bash -c 'early=$(grep -n "Stop stale Argo runs before resolving" .github/workflows/e2e-candidate.yaml | cut -d: -f1); resolve=$(grep -n "Resolve and record one immutable candidate" .github/workflows/e2e-candidate.yaml | cut -d: -f1); [ -n "$early" ] && [ -n "$resolve" ] && [ "$early" -lt "$resolve" ]'
check "env-prep explicitly syncs patched candidate apps" bash -c 'patch=$(grep -n "patch_app inari-e2e-server" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml | cut -d: -f1); sync=$(grep -n "sync_app inari-e2e-server" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml | cut -d: -f1); wait=$(grep -n "wait_app inari-e2e-server" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml | cut -d: -f1); [ -n "$patch" ] && [ -n "$sync" ] && [ -n "$wait" ] && [ "$patch" -lt "$sync" ] && [ "$sync" -lt "$wait" ]'
check "env-prep recovers a failed prior Argo operation without values drift" grep -q '"$phase" != "Failed"' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "resolve and exit both enrich final candidate evidence" bash -c '[ "$(grep -c "runContext.argo" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml)" -eq 2 ]'
check "kubeproxy signature is verified by digest" grep -q 'inari-kubeproxy@\$KUBEPROXY_DIGEST' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "upgrade inputs are not interpolated into shell source" not_in 'upgrade-from-(server|console)-(ref|image)=\$\{\{' .github/workflows/e2e-candidate.yaml
check "every caller grants first-attempt artifact reads" bash -c 'for f in .github/workflows/release-e2e.yaml .github/workflows/e2e-nightly.yaml .github/workflows/e2e-weekly.yaml .github/workflows/e2e-upgrade.yaml .github/workflows/e2e-candidate.yaml; do grep -q "^  actions: read" "$f" || exit 1; done'
check "every caller grants the shared candidate PR permission" bash -c 'for f in .github/workflows/release-e2e.yaml .github/workflows/e2e-nightly.yaml .github/workflows/e2e-weekly.yaml .github/workflows/e2e-upgrade.yaml .github/workflows/e2e-candidate.yaml; do grep -q "^  pull-requests: write" "$f" || exit 1; done'
check "fresh-check chart hashes build package dependencies" grep -q '"dependency", "build"' scripts/rc-candidate.mjs
check "scheduled modes skip only when the RC channel is inactive" grep -q 'RC channel inactive' .github/workflows/e2e-candidate.yaml
check "scheduled resolution depends on the channel-state gate" grep -q 'needs: channel-state' .github/workflows/e2e-candidate.yaml
check "final candidate-result artifact is always uploaded after resolution" grep -q 'rc-candidate-result-${{ github.run_id }}-${{ github.run_attempt }}' .github/workflows/e2e-candidate.yaml
check "failed Argo diagnostics are collected and uploaded before the gate" bash -c 'collect=$(grep -nF "name: Collect failed Argo diagnostics" .github/workflows/e2e-candidate.yaml | cut -d: -f1); upload=$(grep -nF "name: Upload Argo diagnostics" .github/workflows/e2e-candidate.yaml | cut -d: -f1); gate=$(grep -nF "name: Candidate gate result" .github/workflows/e2e-candidate.yaml | cut -d: -f1); [ -n "$collect" ] && [ -n "$upload" ] && [ -n "$gate" ] && [ "$collect" -lt "$upload" ] && [ "$upload" -lt "$gate" ]'
check "failed pod and onExit logs plus small evidence are captured through Argo" diagnostics_logs_and_artifacts
check "Argo diagnostics upload is fail-closed and retained" diagnostics_upload_policy
check "Argo diagnostics are sanitized before upload" diagnostics_sanitization_policy
check "sanitizer runs from exact trusted control when selected bundle lacks it" diagnostics_control_checkout
check "onExit exposes bounded diagnostics summary as an output parameter" diagnostics_output_parameter_policy
check "onExit script mounts trusted source and exposes safe generator context" diagnostics_onexit_mount_policy
check "failed and onExit nodes reach actual log and artifact collection" diagnostics_collection_fixture
check "diagnostics are visible but non-gating while Argo RC is authoritative" diagnostics_non_gating_policy
check "submit semantics preserve Argo result across diagnostics outcomes" diagnostics_submit_semantics
check "console contract OpenAPI digest reaches Argo" grep -q 'contract-openapi-digest' .github/workflows/e2e-candidate.yaml
check "Argo revalidates the contract OpenAPI parameter" grep -q 'serverContractOpenApiDigest == \$contractdigest' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "console contract OpenAPI signature is verified by digest" grep -q 'CONTRACT_OPENAPI_DIGEST' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "resolver fetches unnamed Helm OCI layers by digest" grep -q '"blob", "fetch"' scripts/rc-candidate.mjs
check "agent installs the local digest-verified chart package" grep -q 'helm upgrade --install inari-agent-e2e /tmp/inari-agent-chart.tgz' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "agent no longer re-resolves a mutable chart tag at install" not_in 'VERSION_ARGS|helm upgrade --install inari-agent-e2e oci://' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "release evidence records normalized content and promotion provenance" grep -q 'contentDigest' .github/workflows/release.yaml
check "release publisher shares candidate raw package implementation" release_shared_package
check "release publisher packages the exact merged commit" release_package_exact_commit
check "all bundle charts record exact-source package provenance" package_provenance_annotations
check "release publisher has no divergent Helm packaging implementation" not_in 'helm (dependency build|package)' .github/workflows/release.yaml
check "release publisher validates the exact local package digest" grep -Fq 'actual_package_digest=' .github/workflows/release.yaml
check "release publisher pushes the shared package output" grep -Fq 'helm push "$PACKAGE_PATH"' .github/workflows/release.yaml
check "release publisher byte-compares the exact published package" bash -c 'grep -Fq '"'"'helm pull "oci://ghcr.io/7k-inari/charts/$CHART_NAME"'"'"' .github/workflows/release.yaml && grep -Fq '"'"'cmp "$PACKAGE_PATH" "$published_package"'"'"' .github/workflows/release.yaml'
check "release evidence distinguishes package, manifest, and content digests" bash -c 'grep -Fq -- '"'"'--arg packageDigest "$PACKAGE_DIGEST"'"'"' .github/workflows/release.yaml && grep -Fq '"'"'packageDigest: $packageDigest'"'"' .github/workflows/release.yaml && grep -Fq '"'"'digest: $digest'"'"' .github/workflows/release.yaml && grep -Fq '"'"'contentDigest: $contentDigest'"'"' .github/workflows/release.yaml'
check "merged release detection uses the Actions token for label mutations" grep -Fq 'token: ${{ secrets.GITHUB_TOKEN }}' .github/workflows/release.yaml
check "release-pr App token has pinned inputs and exact permissions" release_pr_app_token_permissions .github/workflows/release-please.yml
check "chart-sync App token has pinned inputs and exact permissions" chart_sync_app_token_permissions .github/workflows/chart-sync.yml
check "release-pr App token immediately precedes guarded release-please" release_pr_app_token_order
check "chart-sync App token is first and immediately precedes main checkout" chart_sync_app_token_order
check "release-pr initial checkout remains independent of the App token" release_pr_initial_checkout_unchanged
check "Release PR maintenance uses only the generated App token" grep -Fq 'token: ${{ steps.app-token.outputs.token }}' .github/workflows/release-please.yml
check "chart-sync checkout uses only the generated App token" grep -Fq 'token: ${{ steps.app-token.outputs.token }}' .github/workflows/chart-sync.yml
check "Release PR maintenance has no PAT or Actions-token fallback" not_in 'RELEASE_PLEASE_TOKEN|\|\|[[:space:]]*secrets\.GITHUB_TOKEN' .github/workflows/release-please.yml
check "chart-sync has no PAT or Actions-token fallback" not_in 'RELEASE_PLEASE_TOKEN|\|\|[[:space:]]*secrets\.GITHUB_TOKEN' .github/workflows/chart-sync.yml
check "release-please remains proposal-only" grep -Fq 'skip-github-release: true' .github/workflows/release-please.yml
check "merged release detection remains release-only" grep -Fq 'skip-github-pull-request: true' .github/workflows/release.yaml
check "chart-sync lock refresh keeps the Actions token" grep -Fq 'GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}' .github/workflows/chart-sync.yml
check "chart publication keeps the Actions token" grep -Fq 'echo "${{ secrets.GITHUB_TOKEN }}" | helm registry login' .github/workflows/release.yaml
check "release workflow has no App token generation" not_in 'create-github-app-token|app-token\.outputs\.token' .github/workflows/release.yaml
check "release documentation has no retired PAT prerequisite" not_in 'RELEASE_PLEASE_TOKEN' docs/release.md
check "E2E operator documentation has no retired PAT prerequisite" not_in 'RELEASE_PLEASE_TOKEN' gitops/e2e/README.md
check "candidate result waits for the optional tunnel leg" grep -q 'needs: \[channel-state, resolve, server-integration, submit, kubectl-tunnel\]' .github/workflows/e2e-candidate.yaml
check "candidate result includes the tunnel outcome" grep -q 'tunnel=\$TUNNEL_RESULT' .github/workflows/e2e-candidate.yaml
check "upgrade refs are not interpolated into Argo shell tests" not_in '\[ -n "\{\{workflow\.parameters\.upgrade-from-(server|console)-ref\}\}"' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "previous chart refs require stable tags or full commits" grep -q 'valid_previous_ref' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "upgrade server digest is explicit validated and propagated" upgrade_digest_wiring server
check "upgrade console digest is explicit validated and propagated" upgrade_digest_wiring console
check "upgrade digest validation compares GHCR tags only in upgrade mode" upgrade_digest_validation
check "non-upgrade callers may omit previous image digests" bash -c 'for component in server console; do grep -A2 -F "upgrade-from-${component}-image-digest:" .github/workflows/e2e-candidate.yaml | grep -Fq '"'"'default: ""'"'"' || exit 1; done'
check "env-prep rejects tag-only server and console images" bash -c 'grep -Fq '"'"'$STAGE server image digest must be sha256'"'"' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml && grep -Fq '"'"'$STAGE console image digest must be sha256'"'"' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml'
check "promotion receipts revalidate the current RC PR head" grep -q 'requireCurrentRcPullRequest(receipt.rcPullRequest' scripts/rc-candidate.mjs
check "obsolete upgrade fallback and report importer comments are removed" not_in 'resolve-previous falls back|onExit imports|report \(hard rule' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "active process has no Harbor proxy or scan controls" bash -c '! git grep -i -E "ghcr-proxy|harbor-scan|scan-critical-threshold|HARBOR_ROBOT|harbor\.7kgroup\.org" -- .github/workflows gitops/e2e scripts/e2e docs/e2e docs/release.md'
check "Harbor scanner process assets are removed" bash -c 'test ! -d scripts/e2e/scan && test ! -e gitops/e2e/argo-workflows/harbor-scanner-secret.yaml'
check "server and agent active sources use exact upstream GHCR" bash -c 'grep -Fq '"'"'repository: ghcr.io/7k-inari/inari-server'"'"' gitops/e2e/env/inari-server.yaml && grep -Fq '"'"'value: "ghcr.io/7k-inari/inari-agent"'"'"' gitops/e2e/env/inari-server.yaml && grep -Fq '"'"'repository: ghcr.io/7k-inari/inari-ui-bundle'"'"' gitops/e2e/env/inari-console.yaml'
check "k6 runner uses immutable upstream GHCR digest" grep -Fq 'image: ghcr.io/grafana/k6-operator:runner-v1.7.0@sha256:438608609908bd244420f634634e771e6c180c9c34c3d45e4ae665294889008e' scripts/e2e/load/testrun-template.yaml
check "env-prep requires cosign without Harbor nodes" grep -qF 'depends: (cosign-verify.Succeeded || cosign-verify.Skipped) && (upgrade-fixture.Succeeded || upgrade-fixture.Skipped) && (upgrade-drill-pause.Succeeded || upgrade-drill-pause.Skipped)' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "all non-scan release DAG nodes remain present" bash -c 'for node in resolve cosign-verify env-prep seed chainsaw-verify agent-ensure ginkgo playwright apischema; do grep -Fq "name: $node" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml || exit 1; done'
check "six digest-pinned cosign verification calls remain mandatory" bash -c 'grep -Fq -- '"'"'-p "cosign-verify=true"'"'"' .github/workflows/e2e-candidate.yaml && for var in SERVER_DIGEST KUBEPROXY_DIGEST CONSOLE_DIGEST AGENT_DIGEST OPENAPI_DIGEST CONTRACT_OPENAPI_DIGEST; do grep -Fq "$var" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml || exit 1; done'
check "candidate results retain schema v1 without Harbor fields" bash -c 'grep -Fq '"'"'schemaVersion: 1,'"'"' scripts/rc-candidate.mjs && ! grep -Eq '"'"'harborScan|vulnerabilityEvidence|releaseEligible'"'"' scripts/rc-candidate.mjs'
check "release process discloses removed vulnerability-scan coverage" grep -Fq 'no vulnerability-scan coverage' docs/release.md

check "manual caller exists and uses the shared candidate workflow" bash -c 'grep -Fq "name: e2e-manual" .github/workflows/e2e-manual.yaml && grep -Fq "uses: ./.github/workflows/e2e-candidate.yaml" .github/workflows/e2e-manual.yaml'
check "manual caller is dispatch-only with bounded concurrency" bash -c 'grep -Fq "workflow_dispatch:" .github/workflows/e2e-manual.yaml && grep -Fq "group: e2e-manual" .github/workflows/e2e-manual.yaml && grep -Fq "cancel-in-progress: false" .github/workflows/e2e-manual.yaml && ! grep -Eq "^[[:space:]]+schedule:" .github/workflows/e2e-manual.yaml'
check "manual caller has no issues write or direct operational mutation" not_in 'issues: write|quarantine-sweep|argo submit|aws s3|s3api|helm push|oras push|docker push|cosign sign|gh release|alias' .github/workflows/e2e-manual.yaml
check "manual caller grants only pull-request read" bash -c 'grep -Fq "pull-requests: read" .github/workflows/e2e-manual.yaml && ! grep -Fq "pull-requests: write" .github/workflows/e2e-manual.yaml'
check "manual lock path is fixed" bash -c 'grep -Fq "lock-path: rc-candidate.lock.json" .github/workflows/e2e-manual.yaml && ! grep -Eq "^[[:space:]]+lock-path:.*inputs" .github/workflows/e2e-manual.yaml'
check "manual dispatch groups overrides within the ten-input platform limit" bash -c 'grep -Fq "debug-overrides:" .github/workflows/e2e-manual.yaml && grep -Fq "override-bundle: \${{ inputs.debug-overrides }}" .github/workflows/e2e-manual.yaml'
check "manual resolver uses trusted caller control code" bash -c 'grep -Fq "Checkout trusted manual resolver control" .github/workflows/e2e-candidate.yaml && grep -Fq "ref: \${{ github.sha }}" .github/workflows/e2e-candidate.yaml && grep -Fq "path: control" .github/workflows/e2e-candidate.yaml && grep -Fq "resolve-manual" .github/workflows/e2e-candidate.yaml'
check "manual resolver control is restricted to main" bash -c 'grep -Fq "refs/heads/main" .github/workflows/e2e-candidate.yaml && grep -Fq "refs/heads/main" scripts/rc-candidate.mjs && grep -Fq "refs/heads/main" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml'
check "manual inputs stay out of release and scheduled callers" bash -c '! grep -Eq "manual-debug|override-bundle|server-override|agent-override|console-override|debug-reason" .github/workflows/release-e2e.yaml .github/workflows/e2e-nightly.yaml .github/workflows/e2e-weekly.yaml .github/workflows/e2e-upgrade.yaml'
check "manual debug artifacts have distinct names" bash -c 'grep -Fq "debug-candidate-\${{ github.run_id }}-\${{ github.run_attempt }}" .github/workflows/e2e-candidate.yaml && grep -Fq "debug-candidate-result-\${{ github.run_id }}-\${{ github.run_attempt }}" .github/workflows/e2e-candidate.yaml'
check "debug candidates cannot feed stable promotion" grep -Fq 'green evidence is not a resolver-v3 RC candidate with stable components' scripts/rc-candidate.mjs
check "debug overrides verify source binding and exact agent chart metadata" bash -c 'grep -Fq "verifyArtifactSource" scripts/rc-candidate.mjs && grep -Fq "org.opencontainers.image.revision" scripts/rc-candidate.mjs && grep -Fq "agent chart appVersion" scripts/rc-candidate.mjs'
check "manual resolver rejects unsafe modes and mixed override forms" bash -c 'grep -Fq "stable+nightly is invalid" scripts/rc-candidate.mjs && grep -Fq "smoke never enables quarantined tests" scripts/rc-candidate.mjs && grep -Fq "cannot be mixed" scripts/rc-candidate.mjs'
check "tunnel consumes exact candidate full refs without tag reconstruction" bash -c 'grep -Fq "KUBEPROXY_SOURCE_IMAGE: \${{ needs.resolve.outputs.kubeproxy-ref }}" .github/workflows/e2e-candidate.yaml && grep -Fq "AGENT_SOURCE_IMAGE: \${{ needs.resolve.outputs.agent-image-ref }}" .github/workflows/e2e-candidate.yaml && ! grep -Eq "inari-agent:v\\$\\{\\{ needs.resolve.outputs.agent-version" .github/workflows/e2e-candidate.yaml'
check "Argo independently validates manual debug provenance" bash -c 'grep -Fq ".runContext.event == \"workflow_dispatch\"" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml && grep -Fq ".debug.resolverControlSha" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml && grep -Fq "debug candidates permit only smoke/nightly" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml'
check "Argo and GitHub plumb exact temporary image and chart tags" bash -c 'for name in server-image-tag kubeproxy-image-tag openapi-image-tag contract-openapi-image-tag console-image-tag agent-image-tag agent-chart-tag; do grep -Fq "$name" .github/workflows/e2e-candidate.yaml && grep -Fq "$name" gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml || exit 1; done'
check "agent install consumes the frozen agent tag" grep -Fq 'AGENT_TAG="$AGENT_IMAGE_TAG"' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "agent install only v-prefixes legacy stable submissions" grep -Fq '[ -n "$AGENT_TAG" ] || AGENT_TAG="v$AGENT_IMAGE"' gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml
check "manual debug documentation is non-release and non-gating" bash -c 'grep -Fq "NON-RELEASE / NON-GATING" scripts/rc-candidate.mjs && grep -Fq "manual immutable debug" docs/e2e/test-taxonomy.md && grep -Fq "e2e-manual.yaml" docs/release.md'

if (( failures > 0 )); then
  echo "$failures E2E RC policy check(s) failed" >&2
  exit 1
fi
echo "all E2E RC policy checks passed"
