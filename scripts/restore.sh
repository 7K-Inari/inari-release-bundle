#!/usr/bin/env bash
# Restore a validated format-v2 Inari backup without NATS or nats-box.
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
for required in manifest.json postgres/inari.sql postgres/openfga.sql keycloak/realm-inari.json openfga/stores.json openfga/tuples.json; do
  [[ -s "$BK/$required" ]] || die "backup is missing or has an empty $required"
done
if [[ -e "$BK/nats" ]]; then
  die "legacy JetStream archives are not accepted; preserve/replay history before recreation"
fi
jq -e '(.formatVersion == 2) and (.natsRequired == false)
  and (.completedAt | type == "string" and length > 0)
  and (.contents | type == "array"
    and index("postgres/inari.sql") != null and index("postgres/openfga.sql") != null
    and index("keycloak/realm-inari.json") != null and index("openfga/") != null)' \
  "$BK/manifest.json" >/dev/null || die "unsupported or incomplete format-v2 manifest"
jq -e 'type == "object" and .realm == "inari"' "$BK/keycloak/realm-inari.json" >/dev/null \
  || die "Keycloak realm export is malformed or has the wrong realm"
jq -e 'type == "array" and length <= 1 and all(.[];
  (.id | type == "string" and length > 0) and .name == "inari")' \
  "$BK/openfga/stores.json" >/dev/null || die "OpenFGA store export is malformed or ambiguous"
STORE_COUNT="$(jq 'length' "$BK/openfga/stores.json")"
jq -e '(.tuples | type == "array") and all(.tuples[];
  (.key | type == "object")
  and (.key.user | type == "string" and length > 0)
  and (.key.relation | type == "string" and length > 0)
  and (.key.object | type == "string" and length > 0))' \
  "$BK/openfga/tuples.json" >/dev/null || die "OpenFGA tuple export is malformed or incomplete"
if (( STORE_COUNT == 1 )); then
  [[ -s "$BK/openfga/authorization-models.json" ]] || die "OpenFGA backup is missing authorization-models.json"
  jq -e '(.authorization_models | type == "array" and length > 0) and all(.authorization_models[];
    (.id | type == "string" and length > 0)
    and (.schema_version | type == "string" and length > 0)
    and (.type_definitions | type == "array" and length > 0))' \
    "$BK/openfga/authorization-models.json" >/dev/null || die "OpenFGA authorization-model export is malformed or incomplete"
  jq -e '.authorization_models[0] | del(.id)' "$BK/openfga/authorization-models.json" > "$WORK/fga-model.json" \
    || die "current OpenFGA authorization model is invalid"
fi
log "restoring validated format-v2 backup from $(jq -r .completedAt "$BK/manifest.json")"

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
  username=$(printf %s "$OPS_CLIENT_ID" | sed -e "s/\\\\/\\\\\\\\/g" -e "s/\"/\\\\\"/g")
  password=$(printf %s "$OPS_CLIENT_SECRET" | sed -e "s/\\\\/\\\\\\\\/g" -e "s/\"/\\\\\"/g")
  TOKEN=$(
    {
      printf "%s\n" "url = \"http://keycloak-service:8080/realms/master/protocol/openid-connect/token\"" \
        "request = \"POST\"" "header = \"Content-Type: application/x-www-form-urlencoded\"" \
        "data-urlencode = \"grant_type=password\"" "data-urlencode = \"client_id=admin-cli\""
      printf "data-urlencode = \"username=%s\"\n" "$username"
      printf "data-urlencode = \"password=%s\"\n" "$password"
    } | curl -fsS --max-time 20 --config - | sed -n "s/.*\"access_token\":\"\([^\"]*\)\".*/\1/p"
  )
  [ -n "$TOKEN" ] || exit 1
  token=$(printf %s "$TOKEN" | sed -e "s/\\\\/\\\\\\\\/g" -e "s/\"/\\\\\"/g")
  code=$(
    {
      printf "%s\n" "url = \"http://keycloak-service:8080/admin/realms/inari\"" "request = \"DELETE\""
      printf "header = \"Authorization: Bearer %s\"\n" "$token"
    } | curl -sS --max-time 30 -o /dev/null -w "%{http_code}" --config -
  )
  [ "$code" = 204 ] || [ "$code" = 404 ] || exit 1
  code=$(
    {
      printf "%s\n" "url = \"http://keycloak-service:8080/admin/realms\"" "request = \"POST\"" \
        "header = \"Content-Type: application/json\"" "data-binary = \"@/tmp/input.json\""
      printf "header = \"Authorization: Bearer %s\"\n" "$token"
    } | curl -sS --max-time 60 -o /dev/null -w "%{http_code}" --config -
  )
  [ "$code" = 201 ] || [ "$code" = 409 ] || exit 1
'

if (( STORE_COUNT == 1 )); then
  log "restoring OpenFGA store, current model, and all exported tuples"
  FGA_STORE_ID="$(ops_job_exec "restore-openfga-store-$$" "" "" "" /dev/null -- \
    "curl -fsS --max-time 20 -X POST http://openfga:8080/stores -H 'Content-Type: application/json' -d '{\"name\":\"inari\"}'" | jq -r .id)"
  [[ "$FGA_STORE_ID" != "null" && -n "$FGA_STORE_ID" ]] || die "could not create OpenFGA store"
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
  warn "validated backup contains no OpenFGA store — skipping"
fi

log "restore complete (NATS not required)"
