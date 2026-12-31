#!/usr/bin/env bash
# Offline recovery contract, negative, pagination, and secret-hygiene checks.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SOURCE_DIR="${RECOVERY_SOURCE_DIR:-$SCRIPT_DIR}"
ONLY="${RECOVERY_ONLY:-all}"
# shellcheck source=lib/common.sh
source "$SOURCE_DIR/lib/common.sh"

fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect_fail() {
  local output
  if output=$("$@" 2>&1); then
    fail "command unexpectedly succeeded: $*"
  fi
  printf '%s' "$output"
}
selected() { [[ "$ONLY" == "all" || "$ONLY" == "$1" ]]; }
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
FAKE_BIN="$TMP/bin"
mkdir -p "$FAKE_BIN"

cat > "$FAKE_BIN/kubectl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${KUBE_LOG:-}" ]]; then printf '%s\n' "$*" >> "$KUBE_LOG"; fi
case "$*" in
  *"config use-context"*) exit "${KUBECTL_CONTEXT_RC:-0}" ;;
  *"get application platform-config"*) exit 1 ;;
  *"get pod -l cnpg.io/cluster="*) printf '%s\n' pg-primary ;;
  *"get pod -l job-name="*) printf '%s\n' operations-pod ;;
  *"exec operations-pod -- /bin/sh -c"*)
    command="$*"
    if [[ "$command" == *"POST http://openfga:8080/stores "* ]]; then printf '%s\n' '{"id":"new-store"}'; fi
    if [[ "$command" == *"/authorization-models"* ]]; then printf '%s\n' 201; fi
    if [[ "$command" == *"/write"* ]]; then printf '%s\n' 200; fi
    ;;
  *) : ;;
esac
EOF
cat > "$FAKE_BIN/kind" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${KIND_LOG:-}" ]]; then printf '%s\n' "$*" >> "$KIND_LOG"; fi
if [[ "${1:-}" == "get" ]]; then exit 0; fi
if [[ "${1:-}" == "create" ]]; then exit "${KIND_CREATE_RC:-0}"; fi
if [[ "${1:-}" == "delete" ]]; then exit "${KIND_DELETE_RC:-0}"; fi
exit 0
EOF
cat > "$FAKE_BIN/date" <<'EOF'
#!/usr/bin/env bash
if [[ "${*: -1}" == "+%s" || "${*: -1}" == "%s" ]]; then printf '%s\n' "${FAKE_NOW:-2000}"; else /bin/date "$@"; fi
EOF
chmod +x "$FAKE_BIN/kubectl" "$FAKE_BIN/kind" "$FAKE_BIN/date"
export PATH="$FAKE_BIN:$PATH"

make_archive() { # output variant
  local output="$1" variant="${2:-valid}" root
  root="$TMP/archive-$RANDOM-$RANDOM/root"
  mkdir -p "$root/postgres" "$root/keycloak" "$root/openfga"
  printf 'SELECT 1;\n' > "$root/postgres/inari.sql"
  printf 'SELECT 1;\n' > "$root/postgres/openfga.sql"
  printf '%s\n' '{"realm":"inari"}' > "$root/keycloak/realm-inari.json"
  printf '%s\n' '{"formatVersion":2,"natsRequired":false,"completedAt":"20260101T000000Z","contents":["postgres/inari.sql","postgres/openfga.sql","keycloak/realm-inari.json","openfga/"]}' > "$root/manifest.json"
  printf '%s\n' '[{"id":"store-1","name":"inari"}]' > "$root/openfga/stores.json"
  printf '%s\n' '{"authorization_models":[{"id":"model-current","schema_version":"1.1","type_definitions":[{"type":"user"}]}]}' > "$root/openfga/authorization-models.json"
  printf '%s\n' '{"tuples":[{"key":{"user":"user:1","relation":"viewer","object":"doc:1"}}]}' > "$root/openfga/tuples.json"
  case "$variant" in
    valid) : ;;
    empty-store) printf '%s\n' '[]' > "$root/openfga/stores.json"; rm "$root/openfga/authorization-models.json" ;;
    malformed-stores) printf '%s\n' '{' > "$root/openfga/stores.json" ;;
    missing-model) rm "$root/openfga/authorization-models.json" ;;
    malformed-model) printf '%s\n' '{"authorization_models":[{"id":"","schema_version":"1.1","type_definitions":[]}]}' > "$root/openfga/authorization-models.json" ;;
    malformed-tuples) printf '%s\n' '{"tuples":[{"key":{"user":"","relation":"viewer","object":"doc:1"}}]}' > "$root/openfga/tuples.json" ;;
    legacy) printf '%s\n' '{"formatVersion":1,"natsStreams":1}' > "$root/manifest.json" ;;
    *) fail "unknown archive variant $variant" ;;
  esac
  tar czf "$output" -C "$(dirname "$root")" root
}

make_recovery_input() { # path incident sentinel target wal
  local path="$1" incident="$2" sentinel="$3" target="$4" wal="$5"
  jq -n --arg schema "inari.dr-recovery-input/v1" \
    --argjson sentinel "$sentinel" --argjson target "$target" --argjson wal "$wal" --argjson incident "$incident" \
    '{schema:$schema,pitrTargetEpoch:$target,recoveredSentinelEpoch:$sentinel,sentinelRecovered:true,
      walArchiveEpoch:$wal,incidentDeclaredEpoch:$incident,
      checks:[{name:"pitr",status:"passed"},{name:"sentinel",status:"passed"},{name:"walArchive",status:"passed"}]}' > "$path"
}

make_dr_case() { # directory source-dir
  local dir="$1" source="$2"
  mkdir -p "$dir/lib" "$dir/../charts/inari-platform" "$dir/../gitops"
  cp "$source/dr-drill.sh" "$dir/dr-drill.sh"
  cp "$source/lib/common.sh" "$dir/lib/common.sh"
  printf '\nverify_stack() { return 0; }\n' >> "$dir/lib/common.sh"
  printf '#!/usr/bin/env bash\nexit 0\n' > "$dir/bootstrap.sh"
  printf '#!/usr/bin/env bash\nexit 0\n' > "$dir/restore.sh"
  chmod +x "$dir"/*.sh
  printf x > "$dir/archive.tgz"
}

make_hook() { # path mode
  local path="$1" mode="${2:-pass}"
  if [[ "$mode" == "pass" ]]; then
    cat > "$path" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
cat > "$2/full-verification.json" <<'JSON'
{"schema":"inari.dr-full-verification/v1","checks":[{"name":"openfgaRebuild","status":"passed"},{"name":"permissionMatrix","status":"passed"},{"name":"outboxReplay","status":"passed"},{"name":"canonicalSmoke","status":"passed"},{"name":"agentReconnect","status":"passed"}]}
JSON
EOF
  elif [[ "$mode" == "malformed" ]]; then
    printf '#!/usr/bin/env bash\nprintf %%s "{\\"schema\\":\\"inari.dr-full-verification/v1\\",\\"checks\\":[]}" > "$2/full-verification.json"\n' > "$path"
  elif [[ "$mode" == "fail" ]]; then
    printf '#!/usr/bin/env bash\nexit 1\n' > "$path"
  elif [[ "$mode" == "sleep" ]]; then
    printf '#!/usr/bin/env bash\nsleep 3\n' > "$path"
  else
    fail "unknown hook mode $mode"
  fi
  chmod +x "$path"
}

if selected base; then
  bash -n "$SOURCE_DIR/backup.sh" "$SOURCE_DIR/restore.sh" "$SOURCE_DIR/dr-drill.sh" "$SOURCE_DIR/lib/common.sh"
  if grep -Ev '^[[:space:]]*#' "$SOURCE_DIR/backup.sh" "$SOURCE_DIR/restore.sh" "$SOURCE_DIR/dr-drill.sh" "$SOURCE_DIR/lib/common.sh" \
    | grep -E 'deployment/nats|nats-box|nats[[:space:]]+stream|jsz'; then
    fail "executable NATS/nats-box recovery path remains"
  fi
  grep -q 'curlimages/curl:8.10.1@sha256:d9b4541e214bcd85196d6e92e2753ac6d0ea699f0af5741f8c6cccbfcf00ef4b' "$SOURCE_DIR/lib/common.sh" || fail "operations image is not pinned"
  for field in automountServiceAccountToken runAsNonRoot readOnlyRootFilesystem allowPrivilegeEscalation RuntimeDefault 'mountPath: /tmp' emptyDir; do
    grep -q "$field" "$SOURCE_DIR/lib/common.sh" || fail "restricted Job missing $field"
  done
  make_archive "$TMP/legacy.tgz" legacy
  expect_fail "$SOURCE_DIR/restore.sh" "$TMP/legacy.tgz" | grep -q 'unsupported or incomplete\|unsupported backup format' || fail "legacy archive was not rejected"
  roots="$TMP/two-roots"
  mkdir -p "$roots/root" "$roots/other"
  tar czf "$TMP/two-roots.tgz" -C "$roots" root other
  expect_fail "$SOURCE_DIR/restore.sh" "$TMP/two-roots.tgz" | grep -q 'exactly one root' || fail "multiple roots were not rejected"
fi

if selected R2; then
  case_dir="$TMP/dr-full"
  make_dr_case "$case_dir" "$SOURCE_DIR"
  make_recovery_input "$TMP/recovery.json" 1000 900 950 960
  make_hook "$TMP/hook-pass" pass
  # Numeric environment flags alone must never produce a full-recovery pass.
  if DR_INCIDENT_EPOCH=1000 DR_PITR_TARGET_EPOCH=950 DR_SENTINEL_EPOCH=900 DR_WAL_ARCHIVE_EPOCH=960 \
    DR_SENTINEL_RECOVERED=true DR_VERIFY_HOOK=/bin/true \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/numeric-evidence" >/dev/null 2>&1; then
    fail "numeric flags without machine-readable recovery evidence passed"
  fi

  DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/recovery.json" DR_VERIFY_HOOK="$TMP/hook-pass" FAKE_NOW=2000 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/full-evidence" >/dev/null
  jq -e '.rpoStatus == "passed" and .rtoStatus == "passed" and .rpoSeconds == 100 and .rtoSeconds == 1000
    and .pitrTargetEpoch == 950 and .recoveredSentinelEpoch == 900 and .walArchiveEpoch == 960
    and all(.checks[]; .status == "passed")' "$TMP/full-evidence/evidence.json" >/dev/null \
    || fail "coherent full evidence did not pass with fixed checks"

  make_recovery_input "$TMP/rpo-301.json" 1000 699 950 960
  if DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/rpo-301.json" DR_VERIFY_HOOK="$TMP/hook-pass" FAKE_NOW=2000 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/rpo-301-evidence" >/dev/null 2>&1; then
    fail "RPO 301 seconds passed"
  fi
  make_recovery_input "$TMP/incoherent.json" 1000 900 1001 1002
  if DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/incoherent.json" DR_VERIFY_HOOK="$TMP/hook-pass" FAKE_NOW=2000 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/incoherent-evidence" >/dev/null 2>&1; then
    fail "future PITR target passed"
  fi

  make_hook "$TMP/hook-fail" fail
  if DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/recovery.json" DR_VERIFY_HOOK="$TMP/hook-fail" FAKE_NOW=2000 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/hook-fail-evidence" >/dev/null 2>&1; then
    fail "failed verification hook passed"
  fi
  jq -e '.rtoStatus == "failed" and ([.checks[] | select(.name == "cleanup" or .name == "restore")] | all(.status == "passed"))' \
    "$TMP/hook-fail-evidence/evidence.json" >/dev/null || fail "hook failure evidence was not recorded"

  make_hook "$TMP/hook-sleep" sleep
  if DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/recovery.json" DR_VERIFY_HOOK="$TMP/hook-sleep" DR_VERIFY_TIMEOUT_SECONDS=1 FAKE_NOW=2000 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/timeout-evidence" >/dev/null 2>&1; then
    fail "verification hook timeout passed"
  fi
  jq -e '.rtoStatus == "failed"' "$TMP/timeout-evidence/evidence.json" >/dev/null || fail "timeout failure evidence missing"

  make_hook "$TMP/hook-malformed" malformed
  if DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/recovery.json" DR_VERIFY_HOOK="$TMP/hook-malformed" FAKE_NOW=2000 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/malformed-evidence" >/dev/null 2>&1; then
    fail "incomplete fixed-check hook evidence passed"
  fi

  DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/recovery.json" DR_VERIFY_HOOK="$TMP/hook-pass" FAKE_NOW=4600 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/rto-3600" >/dev/null
  jq -e '.rtoSeconds == 3600 and .rtoStatus == "passed"' "$TMP/rto-3600/evidence.json" >/dev/null || fail "RTO 3600 failed"
  if DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/recovery.json" DR_VERIFY_HOOK="$TMP/hook-pass" FAKE_NOW=4601 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/rto-3601" >/dev/null 2>&1; then
    fail "RTO 3601 seconds passed"
  fi
  jq -e '.rtoStatus == "failed" and .rtoSeconds == 3601' "$TMP/rto-3601/evidence.json" >/dev/null || fail "RTO 3601 failure evidence missing"

  if KIND_DELETE_RC=1 DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/recovery.json" DR_VERIFY_HOOK="$TMP/hook-pass" FAKE_NOW=2000 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/cleanup-failure" >/dev/null 2>&1; then
    fail "cleanup failure passed"
  fi
  jq -e '[.checks[] | select(.name == "cleanup")][0].status == "failed"' "$TMP/cleanup-failure/evidence.json" >/dev/null \
    || fail "cleanup failure was not recorded"

  : > "$TMP/context-failure-kind.log"
  if KIND_LOG="$TMP/context-failure-kind.log" KUBECTL_CONTEXT_RC=1 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" >/dev/null 2>&1; then
    fail "context failure unexpectedly passed"
  fi
  grep -q '^create cluster' "$TMP/context-failure-kind.log" || fail "context-failure fixture did not create a cluster"
  grep -q '^delete cluster' "$TMP/context-failure-kind.log" || fail "context failure leaked the created cluster"

  : > "$TMP/create-failure-kind.log"
  if KIND_LOG="$TMP/create-failure-kind.log" KIND_CREATE_RC=1 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" >/dev/null 2>&1; then
    fail "kind create failure unexpectedly passed"
  fi
  if grep -q '^delete cluster' "$TMP/create-failure-kind.log"; then
    fail "create failure deleted a cluster that was never created"
  fi

  : > "$TMP/normal-kind.log"
  KIND_LOG="$TMP/normal-kind.log" DR_INCIDENT_EPOCH=1000 DR_RECOVERY_EVIDENCE="$TMP/recovery.json" \
    DR_VERIFY_HOOK="$TMP/hook-pass" FAKE_NOW=2000 \
    "$case_dir/dr-drill.sh" "$case_dir/archive.tgz" --require-full-recovery --evidence-dir "$TMP/normal-cleanup" >/dev/null
  grep -q '^create cluster' "$TMP/normal-kind.log" || fail "normal cleanup fixture did not create a cluster"
  grep -q '^delete cluster' "$TMP/normal-kind.log" || fail "normal success did not clean up the cluster"

  [[ "$(dr_rpo_seconds 1000 700)" == "300" ]] || fail "RPO 300 did not pass"
  if dr_rpo_seconds 1000 699 >/dev/null; then fail "RPO 301 helper passed"; fi
  if dr_rpo_seconds 1000 1001 >/dev/null; then fail "future sentinel passed"; fi
  if dr_rpo_seconds 1000 invalid >/dev/null; then fail "malformed sentinel passed"; fi
fi

if selected R3; then
  for variant in malformed-stores missing-model malformed-model malformed-tuples; do
    make_archive "$TMP/$variant.tgz" "$variant"
    : > "$TMP/$variant.kube.log"
    if KUBE_LOG="$TMP/$variant.kube.log" "$SOURCE_DIR/restore.sh" "$TMP/$variant.tgz" >/dev/null 2>&1; then
      fail "$variant was restored"
    fi
    if grep -Eq 'psql|rollout|apply|exec operations-pod' "$TMP/$variant.kube.log"; then
      fail "$variant reached a mutation before archive validation"
    fi
  done
  make_archive "$TMP/valid.tgz" valid
  : > "$TMP/valid.kube.log"
  KUBE_LOG="$TMP/valid.kube.log" "$SOURCE_DIR/restore.sh" "$TMP/valid.tgz" >/dev/null
  make_archive "$TMP/empty-store.tgz" empty-store
  : > "$TMP/empty.kube.log"
  KUBE_LOG="$TMP/empty.kube.log" "$SOURCE_DIR/restore.sh" "$TMP/empty-store.tgz" >/dev/null
fi

make_backup_case() { # directory source-dir
  local dir="$1" source="$2"
  mkdir -p "$dir/lib" "$dir/../charts/inari-platform" "$dir/../gitops"
  cp "$source/backup.sh" "$dir/backup.sh"
  cp "$source/lib/common.sh" "$dir/lib/common.sh"
  cat >> "$dir/lib/common.sh" <<'EOF'
pg_dump_db() { printf 'SELECT 1;\n' > "$2"; }
ops_job_exec() {
  local name="$1"
  shift 5
  [[ "$1" == "--" ]] || return 1
  shift
  local command="$1"
  printf '%s\n' "$name $command" >> "$OPS_LOG"
  case "$name" in
    backup-keycloak-*) printf '%s\n' '{"realm":"inari"}' ;;
    backup-openfga-stores-*)
      if [[ "$command" == *continuation_token=stores-next* ]]; then
        printf '%s\n' '{"stores":[{"id":"store-1","name":"inari"}],"continuation_token":""}'
      else
        printf '%s\n' '{"stores":[],"continuation_token":"stores-next"}'
      fi
      ;;
    backup-openfga-model-*)
      if [[ "$command" == *continuation_token=models-next* ]]; then
        printf '%s\n' '{"authorization_models":[{"id":"model-old","schema_version":"1.1","type_definitions":[{"type":"user"}]}],"continuation_token":""}'
      else
        printf '%s\n' '{"authorization_models":[{"id":"model-current","schema_version":"1.1","type_definitions":[{"type":"user"}]}],"continuation_token":"models-next"}'
      fi
      ;;
    backup-openfga-read-*)
      if [[ "$command" == *tuples-next* ]]; then
        printf '%s\n' '{"tuples":[{"key":{"user":"user:2","relation":"viewer","object":"doc:2"}}],"continuation_token":""}'
      else
        printf '%s\n' '{"tuples":[{"key":{"user":"user:1","relation":"viewer","object":"doc:1"}}],"continuation_token":"tuples-next"}'
      fi
      ;;
    *) return 1 ;;
  esac
}
EOF
  chmod +x "$dir/backup.sh"
}

if selected R4; then
  case_dir="$TMP/backup-pages"
  make_backup_case "$case_dir" "$SOURCE_DIR"
  mkdir "$case_dir/out"
  : > "$TMP/backup-ops.log"
  OPS_LOG="$TMP/backup-ops.log" "$case_dir/backup.sh" "$case_dir/out" >/dev/null
  while read -r job_name _; do
    case "$job_name" in
      backup-*)
        [[ "$job_name" =~ ^[a-z0-9]([-a-z0-9.]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$ ]] \
          || fail "operations Job name is not RFC1123 compliant: $job_name"
        ;;
    esac
  done < "$TMP/backup-ops.log"
  grep -q 'name=inari' "$TMP/backup-ops.log" || fail "store export does not use server-side name filtering"
  grep -q 'continuation_token=stores-next' "$TMP/backup-ops.log" || fail "store continuation page was not requested"
  grep -q 'continuation_token=models-next' "$TMP/backup-ops.log" || fail "model continuation page was not requested"
  archives=("$case_dir/out"/inari-backup-*.tgz)
  if tar tzf "${archives[0]}" | grep -E 'page-|\.ndjson$'; then
    fail "pagination intermediates leaked into the backup archive"
  fi
  mkdir "$case_dir/unpacked"
  tar xzf "${archives[0]}" -C "$case_dir/unpacked"
  root="$(find "$case_dir/unpacked" -mindepth 1 -maxdepth 1 -type d | head -1)"
  jq -e 'length == 1 and .[0].name == "inari"' "$root/openfga/stores.json" >/dev/null || fail "complete store export missing"
  jq -e '(.authorization_models | length == 2) and .authorization_models[0].id == "model-current" and .authorization_models[1].id == "model-old"' \
    "$root/openfga/authorization-models.json" >/dev/null || fail "complete/current model export missing"
  jq -e '.tuples | length == 2' "$root/openfga/tuples.json" >/dev/null || fail "paginated tuples regressed"
fi

cat > "$FAKE_BIN/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$CURL_ARGV_LOG"
payload=""
if [[ "$*" == *"--config -"* ]]; then payload="$(cat)"; fi
if [[ "$payload" == *canary-secret* ]]; then : > "$CURL_CONFIG_RECEIVED"; fi
if [[ "$payload" == *token-canary* ]]; then : > "$CURL_TOKEN_CONFIG_RECEIVED"; fi
if [[ "$*" == *openid-connect/token* || "$payload" == *openid-connect/token* ]]; then
  printf '%s\n' '{"access_token":"token-canary","expires_in":300}'
elif [[ "$payload" == *'"request = "DELETE"'* || "$payload" == *'request = "DELETE"'* ]]; then
  printf '%s\n' 204
elif [[ "$payload" == *'"request = "POST"'* || "$payload" == *'request = "POST"'* ]]; then
  if [[ "$payload" == *'/admin/realms/inari/partial-export'* ]]; then printf '%s\n' '{"realm":"inari"}'; else printf '%s\n' 201; fi
elif [[ "$*" == *partial-export* ]]; then
  printf '%s\n' '{"realm":"inari"}'
else
  printf '%s\n' 200
fi
EOF
chmod +x "$FAKE_BIN/curl"

make_secret_case() { # directory source-dir script
  local dir="$1" source="$2" script="$3"
  mkdir -p "$dir/lib" "$dir/../charts/inari-platform" "$dir/../gitops"
  cp "$source/$script" "$dir/$script"
  cp "$source/lib/common.sh" "$dir/lib/common.sh"
  cat >> "$dir/lib/common.sh" <<'EOF'
pg_dump_db() { printf 'SELECT 1;\n' > "$2"; }
pg_exec() { cat >/dev/null; return 0; }
wait_deployment() { return 0; }
ops_job_exec() {
  local name="$1" secret="$2" input="$5"
  shift 5
  [[ "$1" == "--" ]] || return 1
  shift
  local command="$1"
  if [[ "$name" == *keycloak* ]]; then
    OPS_CLIENT_ID=canary-user OPS_CLIENT_SECRET=canary-secret /bin/sh -c "$command"
  elif [[ "$name" == *openfga-stores* ]]; then
    printf '%s\n' '{"stores":[],"continuation_token":""}'
  else
    return 0
  fi
}
EOF
  chmod +x "$dir/$script"
}

if selected R7; then
  case_dir="$TMP/backup-secret"
  make_secret_case "$case_dir" "$SOURCE_DIR" backup.sh
  mkdir "$case_dir/out"
  : > "$TMP/backup-curl-argv.log"
  rm -f "$TMP/config-received" "$TMP/token-config-received"
  CURL_ARGV_LOG="$TMP/backup-curl-argv.log" CURL_CONFIG_RECEIVED="$TMP/config-received" CURL_TOKEN_CONFIG_RECEIVED="$TMP/token-config-received" \
    "$case_dir/backup.sh" "$case_dir/out" >/dev/null
  if grep -Eq 'canary-secret|token-canary' "$TMP/backup-curl-argv.log"; then
    fail "backup exposed credentials or bearer token in curl argv"
  fi
  [[ -f "$TMP/config-received" && -f "$TMP/token-config-received" ]] || fail "backup secret config was not delivered"

  case_dir="$TMP/restore-secret"
  make_secret_case "$case_dir" "$SOURCE_DIR" restore.sh
  make_archive "$TMP/restore-secret.tgz" empty-store
  : > "$TMP/restore-curl-argv.log"
  rm -f "$TMP/config-received" "$TMP/token-config-received"
  CURL_ARGV_LOG="$TMP/restore-curl-argv.log" CURL_CONFIG_RECEIVED="$TMP/config-received" CURL_TOKEN_CONFIG_RECEIVED="$TMP/token-config-received" \
    "$case_dir/restore.sh" "$TMP/restore-secret.tgz" >/dev/null
  if grep -Eq 'canary-secret|token-canary' "$TMP/restore-curl-argv.log"; then
    fail "restore exposed credentials or bearer token in curl argv"
  fi
  [[ -f "$TMP/config-received" && -f "$TMP/token-config-received" ]] || fail "restore secret config was not delivered"
fi

printf 'offline recovery checks passed (no live DR executed; selection=%s)\n' "$ONLY"
