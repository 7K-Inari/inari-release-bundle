#!/usr/bin/env bash
# Back up PostgreSQL, Keycloak, and OpenFGA without NATS or nats-box.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"

require kubectl jq tar
OUT_DIR="${1:-${BACKUP_DIR:-./backups}}"
STARTED="$(date -u +%Y%m%dT%H%M%SZ | tr '[:upper:]' '[:lower:]')"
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
  client_id=$(printf %s "$OPS_CLIENT_ID" | sed -e "s/\\\\/\\\\\\\\/g" -e "s/\"/\\\\\"/g")
  client_secret=$(printf %s "$OPS_CLIENT_SECRET" | sed -e "s/\\\\/\\\\\\\\/g" -e "s/\"/\\\\\"/g")
  TOKEN=$(
    {
      printf "%s\n" "url = \"http://keycloak-service:8080/realms/inari/protocol/openid-connect/token\"" \
        "request = \"POST\"" "header = \"Content-Type: application/x-www-form-urlencoded\"" \
        "data-urlencode = \"grant_type=client_credentials\""
      printf "data-urlencode = \"client_id=%s\"\n" "$client_id"
      printf "data-urlencode = \"client_secret=%s\"\n" "$client_secret"
    } | curl -fsS --max-time 20 --config - | sed -n "s/.*\"access_token\":\"\([^\"]*\)\".*/\1/p"
  )
  [ -n "$TOKEN" ] || exit 1
  token=$(printf %s "$TOKEN" | sed -e "s/\\\\/\\\\\\\\/g" -e "s/\"/\\\\\"/g")
  {
    printf "%s\n" "url = \"http://keycloak-service:8080/admin/realms/inari/partial-export?exportClients=true&exportGroupsAndRoles=true\"" \
      "request = \"POST\""
    printf "header = \"Authorization: Bearer %s\"\n" "$token"
  } | curl -fsS --max-time 60 --config -
' > "$WORK/keycloak/realm-inari.json"
chmod 600 "$WORK/keycloak/realm-inari.json"
jq -e 'type == "object" and .realm == "inari"' "$WORK/keycloak/realm-inari.json" >/dev/null \
  || die "Keycloak realm export did not contain realm 'inari'"

log "exporting OpenFGA store named 'inari'"
: > "$WORK/openfga/stores.ndjson"
continuation=""
page=0
while :; do
  page=$((page + 1))
  (( page <= 1000 )) || die "OpenFGA store export exceeded 1000 pages"
  query="name=inari&page_size=100"
  if [[ -n "$continuation" ]]; then
    continuation_q="$(jq -rn --arg value "$continuation" '$value|@uri')"
    query="$query&continuation_token=$continuation_q"
  fi
  response="$WORK/openfga/stores-page-$page.json"
  ops_job_exec "backup-openfga-stores-$STARTED-$page-$$" "" "" "" /dev/null -- \
    "curl -fsS --max-time 20 'http://openfga:8080/stores?$query'" > "$response"
  jq -e '.stores | type == "array"' "$response" >/dev/null || die "OpenFGA store page $page is malformed"
  jq -c '.stores[] | select(.name == "inari")' "$response" >> "$WORK/openfga/stores.ndjson"
  continuation="$(jq -r '.continuation_token // empty' "$response")"
  [[ -n "$continuation" ]] || break
done
jq -s '.' "$WORK/openfga/stores.ndjson" > "$WORK/openfga/stores.json"
STORE_COUNT="$(jq 'length' "$WORK/openfga/stores.json")"
(( STORE_COUNT <= 1 )) || die "multiple OpenFGA stores named 'inari' found"

if (( STORE_COUNT == 1 )); then
  STORE_ID="$(jq -r '.[0].id' "$WORK/openfga/stores.json")"
  [[ "$STORE_ID" != "null" && -n "$STORE_ID" ]] || die "OpenFGA store id is empty"
  : > "$WORK/openfga/models.ndjson"
  continuation=""
  page=0
  while :; do
    page=$((page + 1))
    (( page <= 1000 )) || die "OpenFGA authorization-model export exceeded 1000 pages"
    query="page_size=100"
    if [[ -n "$continuation" ]]; then
      continuation_q="$(jq -rn --arg value "$continuation" '$value|@uri')"
      query="$query&continuation_token=$continuation_q"
    fi
    response="$WORK/openfga/models-page-$page.json"
    ops_job_exec "backup-openfga-model-$STARTED-$page-$$" "" "" "" /dev/null -- \
      "curl -fsS --max-time 20 'http://openfga:8080/stores/${STORE_ID}/authorization-models?$query'" > "$response"
    jq -e '.authorization_models | type == "array"' "$response" >/dev/null || die "OpenFGA model page $page is malformed"
    jq -c '.authorization_models[]' "$response" >> "$WORK/openfga/models.ndjson"
    continuation="$(jq -r '.continuation_token // empty' "$response")"
    [[ -n "$continuation" ]] || break
  done
  jq -s '{authorization_models: .}' "$WORK/openfga/models.ndjson" > "$WORK/openfga/authorization-models.json"
  jq -e '.authorization_models | type == "array" and length > 0' "$WORK/openfga/authorization-models.json" >/dev/null \
    || die "OpenFGA store has no authorization model"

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
    jq -e '.tuples | type == "array"' "$response" >/dev/null || die "OpenFGA tuple page $page is malformed"
    jq -c '.tuples[]?' "$response" >> "$WORK/openfga/tuples.ndjson"
    continuation="$(jq -r '.continuation_token // empty' "$response")"
    [[ -n "$continuation" ]] || break
  done
  jq -s '{tuples: .}' "$WORK/openfga/tuples.ndjson" > "$WORK/openfga/tuples.json"
else
  warn "no OpenFGA store named 'inari' yet — writing an empty export"
  jq -n '{tuples: []}' > "$WORK/openfga/tuples.json"
fi

rm -f "$WORK"/openfga/stores.ndjson "$WORK"/openfga/stores-page-*.json \
  "$WORK"/openfga/models.ndjson "$WORK"/openfga/models-page-*.json \
  "$WORK"/openfga/tuples.ndjson "$WORK"/openfga/read-page-*.json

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
