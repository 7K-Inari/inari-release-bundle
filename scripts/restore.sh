#!/usr/bin/env bash
# Restore a format-v2 Inari backup without NATS or nats-box.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/common.sh
source "$SCRIPT_DIR/lib/common.sh"
require kubectl jq tar

SKIP_POSTGRES=false
ARCHIVE=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --skip-postgres) SKIP_POSTGRES=true; shift ;;
    -*) die "unknown option: $1" ;;
    *) [[ -z "$ARCHIVE" ]] || die "usage: restore.sh <backup.tgz> [--skip-postgres]"; ARCHIVE="$1"; shift ;;
  esac
done
[[ -n "$ARCHIVE" && -f "$ARCHIVE" ]] || die "usage: restore.sh <backup.tgz> [--skip-postgres]"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
entries="$(tar tzf "$ARCHIVE")"
[[ -n "$entries" ]] || die "empty backup archive"
if printf '%s\n' "$entries" | grep -Eq '(^/|(^|/)\.\.($|/))'; then
  die "backup archive contains an unsafe path"
fi
if tar tvzf "$ARCHIVE" | awk '$1 ~ /^l/ {found=1} END {exit found ? 0 : 1}'; then
  die "backup archive contains symbolic links"
fi
roots="$(printf '%s\n' "$entries" | awk -F/ '{print $1}' | sort -u)"
[[ "$(printf '%s\n' "$roots" | wc -l)" -eq 1 ]] || die "backup archive must contain exactly one root"
tar xzf "$ARCHIVE" -C "$WORK"
BK="$WORK/$roots"
[[ -f "$BK/manifest.json" ]] || die "not an Inari backup archive"
jq -e '.formatVersion == 2 and .natsRequired == false' "$BK/manifest.json" >/dev/null \
  || die "unsupported backup format; create a format-v2 backup without JetStream"
for required in manifest.json postgres/inari.sql postgres/openfga.sql keycloak/realm-inari.json openfga/stores.json; do
  [[ -f "$BK/$required" ]] || die "backup is missing $required"
done
if [[ -e "$BK/nats" ]]; then
  die "legacy JetStream archives are not accepted; preserve/replay history before recreation"
fi
log "restoring format-v2 backup from $(jq -r .completedAt "$BK/manifest.json")"

if ! $SKIP_POSTGRES; then
  log "restoring PostgreSQL databases"
  pg_exec -v ON_ERROR_STOP=1 -d inari -f - < "$BK/postgres/inari.sql" || die "restore of database 'inari' failed"
  pg_exec -v ON_ERROR_STOP=1 -d openfga -f - < "$BK/postgres/openfga.sql" || die "restore of database 'openfga' failed"
  pg_chown_db() {
    pg_exec -v ON_ERROR_STOP=1 -d "$1" <<SQL
DO \$\$
DECLARE r record;
BEGIN
  FOR r IN SELECT quote_ident(schemaname) AS s, quote_ident(tablename) AS n FROM pg_tables WHERE schemaname NOT LIKE 'pg_%' AND schemaname <> 'information_schema'
  LOOP EXECUTE format('ALTER TABLE %s.%s OWNER TO %I', r.s, r.n, '$2'); END LOOP;
  FOR r IN SELECT quote_ident(schemaname) AS s, quote_ident(sequencename) AS n FROM pg_sequences WHERE schemaname NOT LIKE 'pg_%' AND schemaname <> 'information_schema'
  LOOP EXECUTE format('ALTER SEQUENCE %s.%s OWNER TO %I', r.s, r.n, '$2'); END LOOP;
  FOR r IN SELECT quote_ident(schemaname) AS s, quote_ident(viewname) AS n FROM pg_views WHERE schemaname NOT LIKE 'pg_%' AND schemaname <> 'information_schema'
  LOOP EXECUTE format('ALTER VIEW %s.%s OWNER TO %I', r.s, r.n, '$2'); END LOOP;
END \$\$;
SQL
  }
  pg_chown_db inari inari || die "could not reassign ownership in database 'inari'"
  pg_chown_db openfga openfga || die "could not reassign ownership in database 'openfga'"
else
  warn "skipping PostgreSQL logical restore; externally performed PITR must already be verified"
fi

log "restarting OpenFGA"
kubectl_ns rollout restart deployment/openfga
wait_deployment openfga 300s

log "restoring Keycloak realm 'inari' through the restricted operations Job"
ops_job_exec "restore-keycloak-$$" keycloak-initial-admin username password "$BK/keycloak/realm-inari.json" -- '
  set -eu
  TOKEN=$(curl -fsS --max-time 20 -X POST http://keycloak-service:8080/realms/master/protocol/openid-connect/token \
    -H "Content-Type: application/x-www-form-urlencoded" \
    --data-urlencode "grant_type=password" --data-urlencode "client_id=admin-cli" \
    --data-urlencode "username=${OPS_CLIENT_ID}" --data-urlencode "password=${OPS_CLIENT_SECRET}" \
    | sed -n "s/.*\"access_token\":\"\([^\"]*\)\".*/\1/p")
  [ -n "$TOKEN" ] || exit 1
  code=$(curl -sS --max-time 30 -o /dev/null -w "%{http_code}" -X DELETE http://keycloak-service:8080/admin/realms/inari -H "Authorization: Bearer ${TOKEN}")
  [ "$code" = 204 ] || [ "$code" = 404 ] || exit 1
  code=$(curl -sS --max-time 60 -o /dev/null -w "%{http_code}" -X POST http://keycloak-service:8080/admin/realms \
    -H "Authorization: Bearer ${TOKEN}" -H "Content-Type: application/json" --data-binary @/tmp/input.json)
  [ "$code" = 201 ] || [ "$code" = 409 ] || exit 1
'

if jq -e 'length > 0' "$BK/openfga/stores.json" >/dev/null 2>&1; then
  [[ -f "$BK/openfga/authorization-models.json" && -f "$BK/openfga/tuples.json" ]] \
    || die "OpenFGA backup is incomplete"
  log "restoring OpenFGA store, model, and all exported tuples"
  FGA_STORE_ID="$(ops_job_exec "restore-openfga-store-$$" "" "" "" /dev/null -- \
    "curl -fsS --max-time 20 -X POST http://openfga:8080/stores -H 'Content-Type: application/json' -d '{\"name\":\"inari\"}'" | jq -r .id)"
  [[ "$FGA_STORE_ID" != "null" && -n "$FGA_STORE_ID" ]] || die "could not create OpenFGA store"
  jq '.authorization_models[0] | del(.id)' "$BK/openfga/authorization-models.json" > "$WORK/fga-model.json"
  ops_job_exec "restore-openfga-model-$$" "" "" "" "$WORK/fga-model.json" -- \
    "curl -fsS --max-time 30 -o /dev/null -w '%{http_code}' -X POST http://openfga:8080/stores/${FGA_STORE_ID}/authorization-models -H 'Content-Type: application/json' --data-binary @/tmp/input.json" \
    | grep -q '^201$' || die "could not write OpenFGA authorization model"
  TUPLE_COUNT="$(jq '.tuples | length' "$BK/openfga/tuples.json")"
  offset=0
  while (( offset < TUPLE_COUNT )); do
    jq --argjson offset "$offset" '{writes:{tuple_keys:[.tuples[$offset:$offset+100][]?.key]}}' "$BK/openfga/tuples.json" > "$WORK/fga-write.json"
    ops_job_exec "restore-openfga-tuples-$offset-$$" "" "" "" "$WORK/fga-write.json" -- \
      "curl -fsS --max-time 30 -o /dev/null -w '%{http_code}' -X POST http://openfga:8080/stores/${FGA_STORE_ID}/write -H 'Content-Type: application/json' --data-binary @/tmp/input.json" \
      | grep -q '^200$' || die "could not write OpenFGA tuple batch at offset $offset"
    offset=$((offset + 100))
  done
else
  warn "backup contains no OpenFGA store — skipping"
fi

log "restore complete (NATS not required)"
