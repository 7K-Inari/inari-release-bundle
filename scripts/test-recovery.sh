#!/usr/bin/env bash
# Offline recovery contract checks; never creates a cluster or contacts a live API.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect_fail() {
  local output
  if output=$("$@" 2>&1); then
    fail "command unexpectedly succeeded: $*"
  fi
  printf '%s' "$output"
}

bash -n "$SCRIPT_DIR/backup.sh" "$SCRIPT_DIR/restore.sh" "$SCRIPT_DIR/dr-drill.sh" "$SCRIPT_DIR/lib/common.sh"
if grep -Ev '^[[:space:]]*#' "$SCRIPT_DIR/backup.sh" "$SCRIPT_DIR/restore.sh" "$SCRIPT_DIR/dr-drill.sh" "$SCRIPT_DIR/lib/common.sh" \
  | grep -E 'deployment/nats|nats-box|nats[[:space:]]+stream|jsz'; then
  fail "executable NATS/nats-box recovery path remains"
fi
grep -q 'curlimages/curl:8.10.1@sha256:d9b4541e214bcd85196d6e92e2753ac6d0ea699f0af5741f8c6cccbfcf00ef4b' "$SCRIPT_DIR/lib/common.sh" || fail "operations image is not pinned"
for field in automountServiceAccountToken runAsNonRoot readOnlyRootFilesystem allowPrivilegeEscalation RuntimeDefault 'mountPath: /tmp' emptyDir; do
  grep -q "$field" "$SCRIPT_DIR/lib/common.sh" || fail "restricted Job missing $field"
done

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$TMP/root/postgres" "$TMP/root/keycloak" "$TMP/root/openfga"
printf x > "$TMP/root/postgres/inari.sql"
printf x > "$TMP/root/postgres/openfga.sql"
printf '{}' > "$TMP/root/keycloak/realm-inari.json"
printf '[]' > "$TMP/root/openfga/stores.json"
printf '{"formatVersion":1,"natsStreams":1}' > "$TMP/root/manifest.json"
tar czf "$TMP/legacy.tgz" -C "$TMP" root
expect_fail "$SCRIPT_DIR/restore.sh" "$TMP/legacy.tgz" | grep -q 'unsupported backup format' || fail "legacy JetStream archive was not rejected"
printf '{"formatVersion":2,"natsRequired":false}' > "$TMP/root/manifest.json"
mkdir -p "$TMP/other"
tar czf "$TMP/two-roots.tgz" -C "$TMP" root other
expect_fail "$SCRIPT_DIR/restore.sh" "$TMP/two-roots.tgz" | grep -q 'exactly one root' || fail "multiple archive roots were not rejected"
: > "$TMP/archive.tgz"
expect_fail "$SCRIPT_DIR/dr-drill.sh" "$TMP/archive.tgz" --require-full-recovery --evidence-dir "$TMP/evidence" | grep -q 'incident and sentinel' || fail "missing full-recovery evidence was accepted"
DR_INCIDENT_EPOCH=1000 DR_SENTINEL_EPOCH=699 DR_PITR_TARGET_EPOCH=900 DR_WAL_ARCHIVE_EPOCH=950 \
DR_SENTINEL_RECOVERED=true DR_VERIFY_HOOK=/bin/true \
  expect_fail "$SCRIPT_DIR/dr-drill.sh" "$TMP/archive.tgz" --require-full-recovery --evidence-dir "$TMP/evidence" \
  | grep -q 'RPO must be between 0 and 300 seconds' || fail "RPO 301 seconds was accepted"

[[ "$(dr_rpo_seconds 1000 700)" == "300" ]] || fail "RPO 300 did not pass"
if dr_rpo_seconds 1000 699 >/dev/null; then fail "RPO 301 helper passed"; fi
if dr_rpo_seconds 1000 1001 >/dev/null; then fail "future sentinel passed"; fi
if dr_rpo_seconds 1000 invalid >/dev/null; then fail "malformed sentinel passed"; fi

printf 'offline recovery checks passed (no live DR executed)\n'
