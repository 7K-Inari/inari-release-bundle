#!/usr/bin/env bash
# Logical fresh-kind restore drill plus optional full PITR/RPO/RTO evidence hooks.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

KEEP=false
SKIP_KIND=false
FULL=false
EVIDENCE_DIR=""
ARCHIVE=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --keep) KEEP=true; shift ;;
    --skip-kind) SKIP_KIND=true; shift ;;
    --require-full-recovery) FULL=true; shift ;;
    --evidence-dir) EVIDENCE_DIR="${2:?--evidence-dir requires a path}"; shift 2 ;;
    -*) die "unknown option: $1" ;;
    *) [[ -z "$ARCHIVE" ]] || die "usage: dr-drill.sh <backup.tgz> [--skip-kind] [--keep] [--evidence-dir DIR] [--require-full-recovery]"; ARCHIVE="$1"; shift ;;
  esac
done
[[ -n "$ARCHIVE" && -f "$ARCHIVE" ]] || die "backup archive not found: $ARCHIVE"
ARCHIVE="$(cd "$(dirname "$ARCHIVE")" && pwd)/$(basename "$ARCHIVE")"

INCIDENT="${DR_INCIDENT_EPOCH:-}"
SENTINEL="${DR_SENTINEL_EPOCH:-}"
if [[ -n "$INCIDENT" && -n "$SENTINEL" ]]; then
  RPO="$(dr_rpo_seconds "$INCIDENT" "$SENTINEL")" || die "RPO must be between 0 and 300 seconds with a non-future sentinel"
fi
if $FULL; then
  [[ -n "$EVIDENCE_DIR" ]] || die "--require-full-recovery requires --evidence-dir"
  [[ "$INCIDENT" =~ ^[0-9]+$ && "$SENTINEL" =~ ^[0-9]+$ ]] || die "full recovery requires incident and sentinel epochs"
  [[ "${DR_PITR_TARGET_EPOCH:-}" =~ ^[0-9]+$ ]] || die "full recovery requires DR_PITR_TARGET_EPOCH"
  [[ "${DR_WAL_ARCHIVE_EPOCH:-}" =~ ^[0-9]+$ ]] || die "full recovery requires DR_WAL_ARCHIVE_EPOCH"
  [[ "${DR_SENTINEL_RECOVERED:-}" == "true" ]] || die "full recovery requires DR_SENTINEL_RECOVERED=true"
  [[ -n "${DR_VERIFY_HOOK:-}" && -x "${DR_VERIFY_HOOK:-}" ]] || die "full recovery requires an executable DR_VERIFY_HOOK"
fi

DR_CLUSTER="${DR_CLUSTER_NAME:-inari-dr}"
export KIND_CLUSTER_NAME="$DR_CLUSTER"
require kind kubectl jq
cleanup() {
  if ! $KEEP; then
    log "tearing down DR kind cluster '$DR_CLUSTER'"
    kind delete cluster --name "$DR_CLUSTER" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

if $SKIP_KIND; then
  kubectl config use-context "kind-${DR_CLUSTER}" >/dev/null
else
  kind get clusters 2>/dev/null | grep -qx "$DR_CLUSTER" \
    && die "cluster '$DR_CLUSTER' already exists"
  kind create cluster --name "$DR_CLUSTER"
  kubectl config use-context "kind-${DR_CLUSTER}" >/dev/null
fi
"$SCRIPT_DIR/bootstrap.sh" --skip-kind
if $FULL; then
  "$SCRIPT_DIR/restore.sh" "$ARCHIVE" --skip-postgres
else
  "$SCRIPT_DIR/restore.sh" "$ARCHIVE"
fi
verify_stack bootstrap dr
if [[ -n "${DR_VERIFY_HOOK:-}" ]]; then
  "$DR_VERIFY_HOOK" "$DR_CLUSTER" "$EVIDENCE_DIR"
fi
COMPLETED="$(date -u +%s)"

RPO_STATUS="not_proven"
RTO_STATUS="not_proven"
RPO_JSON="null"
RTO_JSON="null"
MODE="logical"
if $FULL; then
  MODE="pitr+full-verification"
  RPO="$(dr_rpo_seconds "$INCIDENT" "$SENTINEL")"
  RTO=$((COMPLETED - INCIDENT))
  (( RTO >= 0 && RTO <= 3600 )) || die "RTO exceeded 3600 seconds"
  RPO_STATUS="passed"
  RTO_STATUS="passed"
  RPO_JSON="$RPO"
  RTO_JSON="$RTO"
fi

if [[ -n "$EVIDENCE_DIR" ]]; then
  mkdir -p "$EVIDENCE_DIR"
  chmod 700 "$EVIDENCE_DIR"
  INCIDENT_JSON="${INCIDENT:-0}"
  jq -n --arg schema "inari.dr-evidence/v1" --arg mode "$MODE" \
    --argjson incident "$INCIDENT_JSON" --argjson completed "$COMPLETED" \
    --argjson rpo "$RPO_JSON" --argjson rto "$RTO_JSON" \
    --arg rpoStatus "$RPO_STATUS" --arg rtoStatus "$RTO_STATUS" \
    '{schema:$schema,mode:$mode,incidentDeclaredEpoch:$incident,verificationCompletedEpoch:$completed,
      rpoSeconds:$rpo,rtoSeconds:$rto,rpoLimitSeconds:300,rtoLimitSeconds:3600,
      rpoStatus:$rpoStatus,rtoStatus:$rtoStatus,natsRequired:false,
      checks:[{name:"restore",status:"passed"},{name:"fullVerification",status:(if $mode == "logical" then "not_proven" else "passed" end)}]}' \
    > "$EVIDENCE_DIR/evidence.json"
  chmod 600 "$EVIDENCE_DIR/evidence.json"
fi

if $FULL; then
  log "FULL RECOVERY PASSED: RPO ${RPO}s <= 300s; RTO ${RTO}s <= 3600s"
else
  log "LOGICAL RESTORE PASSED — RPO/RTO NOT PROVEN (W6 PITR/full-verification required)"
fi
if $KEEP; then
  log "cluster kept: kubectl config use-context kind-${DR_CLUSTER}"
fi
