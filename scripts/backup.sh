#!/usr/bin/env bash
# Back up PostgreSQL, Keycloak, and OpenFGA without NATS or nats-box.
set -euo pipefail


SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

require kubectl jq tar
OUT_DIR="${1:-${BACKUP_DIR:-./backups}}"
STARTED="$(date -u +%Y%m%dT%H%M%SZ)"
WORK="$(mktemp -d)/inari-backup-$STARTED"
mkdir -p "$WORK/postgres" "$WORK/keycloak" "$WORK/openfga" "$OUT_DIR"
chmod 700 "$WORK" "$OUT_DIR"
trap 'rm -rf "$(dirname "$WORK")"' EXIT

log "backing up PostgreSQL databases (CNPG cluster: $PG_CLUSTER)"
pg_dump_db inari "$WORK/postgres/inari.sql"
pg_dump_db openfga "$WORK/postgres/openfga.sql"

log "exporting Keycloak realm 'inari'"
ops_job_exec "backup-keycloak-$STARTED-$$" inari-keycloak-admin client-id client-secret /dev/null -- '
  set -eu
  TOKEN=$(curl -fsS --max-time 20 -X POST http://keycloak-service:8080/realms/inari/protocol/openid-connect/token \
    -H "Content-Type: application/x-www-form-urlencoded" \
    --data-urlencode "grant_type=client_credentials" \
    --data-urlencode "client_id=${OPS_CLIENT_ID}" \
    --data-urlencode "client_secret=${OPS_CLIENT_SECRET}" | sed -n "s/.*\"access_token\":\"\([^\"]*\)\".*/\1/p")
  [ -n "$TOKEN" ] || exit 1
  curl -fsS --max-time 60 -X POST "http://keycloak-service:8080/admin/realms/inari/partial-export?exportClients=true&exportGroupsAndRoles=true" \
    -H "Accept: application/json" -H "Authorization: Bearer ${TOKEN}"
' > "$WORK/keycloak/realm-inari.json"
chmod 600 "$WORK/keycloak/realm-inari.json"
jq -e '.realm == "inari"' "$WORK/keycloak/realm-inari.json" >/dev/null \
  || die "Keycloak realm export did not contain realm 'inari'"

log "exporting OpenFGA model and tuples"
ops_job_exec "backup-openfga-stores-$STARTED-$$" "" "" "" /dev/null -- \
  'curl -fsS --max-time 20 http://openfga:8080/stores' > "$WORK/openfga/stores.json"
jq '[.stores[] | select(.name == "inari")]' "$WORK/openfga/stores.json" > "$WORK/openfga/stores.json.tmp"
mv "$WORK/openfga/stores.json.tmp" "$WORK/openfga/stores.json"
STORE_COUNT="$(jq 'length' "$WORK/openfga/stores.json")"
if (( STORE_COUNT == 1 )); then
  STORE_ID="$(jq -r '.[0].id' "$WORK/openfga/stores.json")"
  ops_job_exec "backup-openfga-model-$STARTED-$$" "" "" "" /dev/null -- \
    "curl -fsS --max-time 20 http://openfga:8080/stores/${STORE_ID}/authorization-models" \
    > "$WORK/openfga/authorization-models.json"

  continuation=""
  : > "$WORK/openfga/tuples.ndjson"
  page=0
  while :; do
    page=$((page + 1))
    (( page <= 1000 )) || die "OpenFGA tuple export exceeded 1000 pages"
    payload="$(jq -cn --arg continuation "$continuation" '{continuation_token:$continuation}')"
    response="$WORK/openfga/read-page-$page.json"
    ops_job_exec "backup-openfga-read-$STARTED-$page-$$" "" "" "" /dev/null -- \
      "curl -fsS --max-time 30 -X POST http://openfga:8080/stores/${STORE_ID}/read -H 'Content-Type: application/json' -d '$payload'" \
      > "$response"
    jq -e '.tuples != null' "$response" >/dev/null || die "OpenFGA tuple page $page is malformed"
    jq -c '.tuples[]?' "$response" >> "$WORK/openfga/tuples.ndjson"
    continuation="$(jq -r '.continuation_token // empty' "$response")"
    [[ -n "$continuation" ]] || break
  done
  jq -s '{tuples: .}' "$WORK/openfga/tuples.ndjson" > "$WORK/openfga/tuples.json"
  rm -f "$WORK/openfga/tuples.ndjson" "$WORK"/openfga/read-page-*.json
elif (( STORE_COUNT > 1 )); then
  die "multiple OpenFGA stores named 'inari' found"
else
  warn "no OpenFGA store named 'inari' yet — writing an empty export"
  jq -n '{tuples: []}' > "$WORK/openfga/tuples.json"
fi

log "writing format-v2 manifest"
jq -n \
  --arg started "$STARTED" \
  --arg completed "$(date -u +%Y%m%dT%H%M%SZ)" \
  --arg chartVersion "$(kubectl get application platform-config -n argocd -o jsonpath='{.spec.source.path}/{.spec.source.targetRevision}' 2>/dev/null || echo gitops)" \
  --arg pgCluster "$PG_CLUSTER" \
  --argjson openfgaStores "$STORE_COUNT" \
  '{formatVersion: 2, startedAt: $started, completedAt: $completed, chart: $chartVersion,
    cnpgCluster: $pgCluster, openfgaStores: $openfgaStores, natsRequired: false,
    contents: ["postgres/inari.sql", "postgres/openfga.sql", "keycloak/realm-inari.json", "openfga/"]}' \
  > "$WORK/manifest.json"

ARCHIVE="$OUT_DIR/inari-backup-$STARTED.tgz"
tar czf "$ARCHIVE" -C "$(dirname "$WORK")" "$(basename "$WORK")"
chmod 600 "$ARCHIVE"
log "backup written to $ARCHIVE (NATS not required; logical backup is not PITR proof)"
