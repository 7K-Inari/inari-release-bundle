#!/usr/bin/env bash
# Logical fresh-kind restore drill plus machine-checked full PITR/RPO/RTO evidence.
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

DR_CLUSTER="${DR_CLUSTER_NAME:-inari-dr}"
export KIND_CLUSTER_NAME="$DR_CLUSTER"
INCIDENT="${DR_INCIDENT_EPOCH:-}"
RECOVERY_EVIDENCE="${DR_RECOVERY_EVIDENCE:-}"
VERIFY_TIMEOUT="${DR_VERIFY_TIMEOUT_SECONDS:-900}"
RPO_STATUS="not_proven"
RTO_STATUS="not_proven"
PITR_STATUS="not_proven"
SENTINEL_STATUS="not_proven"
WAL_STATUS="not_proven"
RESTORE_STATUS="not_proven"
OPENFGA_STATUS="not_proven"
MATRIX_STATUS="not_proven"
REPLAY_STATUS="not_proven"
SMOKE_STATUS="not_proven"
AGENT_STATUS="not_proven"
CLEANUP_STATUS="not_proven"
RPO_JSON="null"
RTO_JSON="null"
MODE="logical"
CLUSTER_READY=false

write_evidence() {
  [[ -n "$EVIDENCE_DIR" ]] || return 0
  mkdir -p "$EVIDENCE_DIR"
  chmod 700 "$EVIDENCE_DIR"
  local completed incident_json
  completed="$(date -u +%s)"
  incident_json="${INCIDENT:-0}"
  jq -n --arg schema "inari.dr-evidence/v1" --arg mode "$MODE" \
    --argjson incident "$incident_json" --argjson completed "$completed" \
    --argjson pitrTarget "${PITR_TARGET:-0}" --argjson sentinel "${SENTINEL:-0}" --argjson walArchive "${WAL_ARCHIVE:-0}" \
    --argjson rpo "$RPO_JSON" --argjson rto "$RTO_JSON" \
    --arg rpoStatus "$RPO_STATUS" --arg rtoStatus "$RTO_STATUS" \
    --arg pitrStatus "$PITR_STATUS" --arg sentinelStatus "$SENTINEL_STATUS" --arg walStatus "$WAL_STATUS" \
    --arg restoreStatus "$RESTORE_STATUS" --arg openfgaStatus "$OPENFGA_STATUS" \
    --arg matrixStatus "$MATRIX_STATUS" --arg replayStatus "$REPLAY_STATUS" \
    --arg smokeStatus "$SMOKE_STATUS" --arg agentStatus "$AGENT_STATUS" --arg cleanupStatus "$CLEANUP_STATUS" \
    '{schema:$schema,mode:$mode,incidentDeclaredEpoch:$incident,verificationCompletedEpoch:$completed,
      pitrTargetEpoch:$pitrTarget,recoveredSentinelEpoch:$sentinel,walArchiveEpoch:$walArchive,
      rpoSeconds:$rpo,rtoSeconds:$rto,rpoLimitSeconds:300,rtoLimitSeconds:3600,
      rpoStatus:$rpoStatus,rtoStatus:$rtoStatus,natsRequired:false,
      checks:[{name:"pitr",status:$pitrStatus},{name:"sentinel",status:$sentinelStatus},
        {name:"walArchive",status:$walStatus},{name:"restore",status:$restoreStatus},
        {name:"openfgaRebuild",status:$openfgaStatus},{name:"permissionMatrix",status:$matrixStatus},
        {name:"outboxReplay",status:$replayStatus},{name:"canonicalSmoke",status:$smokeStatus},
        {name:"agentReconnect",status:$agentStatus},{name:"cleanup",status:$cleanupStatus}]}' \
    > "$EVIDENCE_DIR/evidence.json"
  chmod 600 "$EVIDENCE_DIR/evidence.json"
}

finish() {
  local rc=$?
  trap - EXIT
  if $CLUSTER_READY && ! $KEEP; then
    log "tearing down DR kind cluster '$DR_CLUSTER'"
    if kind delete cluster --name "$DR_CLUSTER" >/dev/null 2>&1; then
      CLEANUP_STATUS="passed"
    else
      CLEANUP_STATUS="failed"
      rc=1
    fi
  fi
  if (( rc != 0 )) && $FULL; then
    [[ "$RPO_STATUS" == "passed" ]] || RPO_STATUS="failed"
    [[ "$RTO_STATUS" == "passed" ]] || RTO_STATUS="failed"
  fi
  write_evidence || rc=$?
  exit "$rc"
}
trap finish EXIT

if $FULL; then
  MODE="pitr+full-verification"
  [[ -n "$EVIDENCE_DIR" ]] || die "--require-full-recovery requires --evidence-dir"
  [[ -n "$RECOVERY_EVIDENCE" && -f "$RECOVERY_EVIDENCE" ]] || die "full recovery requires DR_RECOVERY_EVIDENCE"
  [[ "$INCIDENT" =~ ^[0-9]+$ ]] || die "full recovery requires DR_INCIDENT_EPOCH"
  fields="$(dr_validate_recovery_evidence "$RECOVERY_EVIDENCE" "$INCIDENT")" \
    || die "PITR/sentinel/WAL evidence is malformed, incomplete, or incoherent"
  read -r PITR_TARGET SENTINEL WAL_ARCHIVE RPO <<< "$fields"
  RPO_JSON="$RPO"
  RPO_STATUS="passed"
  PITR_STATUS="passed"
  SENTINEL_STATUS="passed"
  WAL_STATUS="passed"
  [[ "$VERIFY_TIMEOUT" =~ ^[0-9]+$ ]] || die "DR_VERIFY_TIMEOUT_SECONDS must be a positive integer"
  (( VERIFY_TIMEOUT > 0 && VERIFY_TIMEOUT <= 3600 )) || die "DR_VERIFY_TIMEOUT_SECONDS must be between 1 and 3600"
  [[ -n "${DR_VERIFY_HOOK:-}" && -x "${DR_VERIFY_HOOK:-}" ]] || die "full recovery requires an executable DR_VERIFY_HOOK"
fi

require kind kubectl jq
if $FULL; then
  require timeout
fi
if $SKIP_KIND; then
  kubectl config use-context "kind-${DR_CLUSTER}" >/dev/null
  CLUSTER_READY=true
else
  kind get clusters 2>/dev/null | grep -qx "$DR_CLUSTER" \
    && die "cluster '$DR_CLUSTER' already exists"
  kind create cluster --name "$DR_CLUSTER"
  CLUSTER_READY=true
  kubectl config use-context "kind-${DR_CLUSTER}" >/dev/null
fi
RESTORE_STATUS="failed"
"$SCRIPT_DIR/bootstrap.sh" --skip-kind
if $FULL; then
  "$SCRIPT_DIR/restore.sh" "$ARCHIVE" --skip-postgres
else
  "$SCRIPT_DIR/restore.sh" "$ARCHIVE"
fi
verify_stack bootstrap dr
RESTORE_STATUS="passed"
if $FULL; then
  mkdir -p "$EVIDENCE_DIR"
  chmod 700 "$EVIDENCE_DIR"
  OPENFGA_STATUS="failed"
  MATRIX_STATUS="failed"
  REPLAY_STATUS="failed"
  SMOKE_STATUS="failed"
  AGENT_STATUS="failed"
  timeout "$VERIFY_TIMEOUT" "$DR_VERIFY_HOOK" "$DR_CLUSTER" "$EVIDENCE_DIR" "$RECOVERY_EVIDENCE"
  dr_validate_full_verification "$EVIDENCE_DIR/full-verification.json" \
    || die "full-verification.json is missing, malformed, incomplete, or not passed"
  OPENFGA_STATUS="passed"
  MATRIX_STATUS="passed"
  REPLAY_STATUS="passed"
  SMOKE_STATUS="passed"
  AGENT_STATUS="passed"
fi
COMPLETED="$(date -u +%s)"
if $FULL; then
  RTO=$((COMPLETED - INCIDENT))
  RTO_JSON="$RTO"
  (( RTO >= 0 && RTO <= 3600 )) || die "RTO exceeded 3600 seconds"
  RTO_STATUS="passed"
  log "FULL RECOVERY PASSED: RPO ${RPO}s <= 300s; RTO ${RTO}s <= 3600s"
else
  log "LOGICAL RESTORE PASSED — RPO/RTO NOT PROVEN (W6 PITR/full-verification required)"
fi
if $KEEP; then
  log "cluster kept: kubectl config use-context kind-${DR_CLUSTER}"
fi
