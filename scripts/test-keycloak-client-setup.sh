#!/usr/bin/env bash
# Offline rendered-Job controls for stale and composite Keycloak role mappings.
# No cluster, credentials, or real Keycloak endpoint is used.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
for tool in helm yq jq python3; do
  command -v "$tool" >/dev/null || { echo "missing required tool: $tool" >&2; exit 1; }
done

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
fail() { echo "client-setup validation: $*" >&2; exit 1; }
assert_jq() { # expression file description
  jq -e "$1" "$2" >/dev/null || fail "$3"
}

helm template inari-platform charts/inari-platform \
  --show-only templates/keycloak/client-setup-job.yaml > "$TMP/job.yaml"
image=$(yq -r '.spec.template.spec.containers[0].image' "$TMP/job.yaml")
yq -r '.spec.template.spec.containers[0].args[0]' "$TMP/job.yaml" > "$TMP/client-setup.sh"

mkdir -p "$TMP/bin"
cat > "$TMP/bin/curl" <<'EOF'
#!/bin/sh
exec python3 "$FAKE_CURL_PY" "$@"
EOF
chmod +x "$TMP/bin/curl"
export PATH="$TMP/bin:$PATH"
export FAKE_CURL_PY="$ROOT/scripts/testdata/keycloak-client-setup/fake_curl.py"
export FAKE_STATE="$TMP/state.json"
export FAKE_CALLS="$TMP/calls.json"
export KC_BASE="http://fake-keycloak"
export KC_LOGIN_THEME="inari"
export ADMIN_CLIENT_ID="inari-platform-admin"
export ADMIN_CLIENT_SECRET="inari-dev-admin-client"
export KC_ADMIN_USER="fake-admin"
export KC_ADMIN_PASSWORD="fake-password"
export PROV_CLIENT_ID="inari-keycloak-provisioner"
export PROV_CLIENT_SECRET="fake-provisioner-secret"

required_roles='manage-organizations view-organizations query-organizations manage-users view-users query-users manage-clients view-clients query-clients manage-identity-providers view-identity-providers query-groups manage-realm view-realm'
make_state() { # normal|missing-required
  local mode="$1" platform='[]'
  local role
  for role in $required_roles; do
    platform=$(jq -c --arg name "$role" '. + [{id:("role-"+$name),name:$name,composite:false}]' <<< "$platform")
  done
  platform=$(jq -c '. + [
    {id:"custom-allowed-id",name:"custom-allowed",composite:false},
    {id:"realm-admin-id",name:"realm-admin",composite:false},
    {id:"impersonation-id",name:"impersonation",composite:false},
    {id:"manage-events-id",name:"manage-events",composite:false},
    {id:"manage-authorization-id",name:"manage-authorization",composite:false}
  ]' <<< "$platform")
  if [ "$mode" = missing-required ]; then
    platform=$(jq -c 'map(select(.name != "view-users"))' <<< "$platform")
  fi
  jq -n --argjson platformMappings "$platform" '{
    realm:{realm:"inari",loginTheme:"inari"},
    organizations:[{id:"platform",alias:"platform"},{id:"acme",alias:"acme"}],
    platformMappings:$platformMappings,
    provisionerMappings:[
      {id:"create-realm-id",name:"create-realm",composite:false},
      {id:"default-roles-master-id",name:"default-roles-master",composite:true,
       composites:{realm:[{id:"offline-id",name:"offline_access"}],
       client:{account:[{id:"profile-id",name:"view-profile"}]}}},
      {id:"provisioner-manage-events-id",name:"manage-events",composite:false}
    ],
    client:{id:"admin-client-uuid",clientId:"inari-platform-admin",secret:"stale-secret",serviceAccountsEnabled:true},
    deleted:{}
  }' > "$FAKE_STATE"
  printf '[]\n' > "$FAKE_CALLS"
}

make_state normal
if ! /bin/sh "$TMP/client-setup.sh" > "$TMP/normal.out" 2>&1; then
  cat "$TMP/normal.out" >&2
  fail "rendered Job rejected stale mappings instead of repairing them"
fi
[ "$image" = "alpine/k8s:1.35.10" ] || fail "Job image must provide structured JSON tooling, got $image"

expected_platform="[$(printf '"%s",' $required_roles)\"custom-allowed\"]"
assert_jq "(.platformMappings | map(.name) | sort) == ($expected_platform | sort)" "$FAKE_STATE" \
  "platform admin must retain exactly the 14 required roles plus the unrelated allowed role"
assert_jq '(.deleted.platformMappings | sort) == (["impersonation","manage-authorization","manage-events","realm-admin"] | sort)' "$FAKE_STATE" \
  "platform revocation must delete exactly the four forbidden roles"
assert_jq '.provisionerMappings == [{id:"create-realm-id",name:"create-realm",composite:false}]' "$FAKE_STATE" \
  "provisioner must retain exactly create-realm"
assert_jq '(.deleted.provisionerMappings | sort) == (["default-roles-master","manage-events"] | sort)' "$FAKE_STATE" \
  "provisioner revocation must remove exactly non-create-realm mappings"
assert_jq '.organizations == [{id:"platform",alias:"platform"},{id:"acme",alias:"acme"}]' "$FAKE_STATE" \
  "organizations must remain unchanged"
assert_jq '.client.secret == "inari-dev-admin-client" and .client.clientId == "inari-platform-admin" and .client.serviceAccountsEnabled == true' "$FAKE_STATE" \
  "existing client secret must converge with read-back while preserving the full client representation"
assert_jq 'map(select(.method == "DELETE" and (.path | contains("sa-provisioner")))) | length == 1' "$FAKE_CALLS" \
  "provisioner stale roles must be revoked in one structured DELETE"
assert_jq '(.[] | select(.method == "DELETE" and (.path | contains("sa-provisioner"))) | .payload[] | select(.name == "default-roles-master") | .composite) == true' "$FAKE_CALLS" \
  "composite role must survive JSON serialization unchanged"
assert_jq '(.[] | select(.method == "DELETE" and (.path | contains("sa-provisioner"))) | .payload[] | select(.name == "default-roles-master") | .composites.realm[0].name) == "offline_access"' "$FAKE_CALLS" \
  "nested composite content must survive JSON serialization unchanged"

make_state missing-required
set +e
/bin/sh "$TMP/client-setup.sh" > "$TMP/missing.out" 2>&1
status=$?
set -e
[ "$status" -ne 0 ] || fail "missing required role unexpectedly passed"
grep -Fq 'required role view-users is missing on read-back' "$TMP/missing.out" \
  || { cat "$TMP/missing.out" >&2; fail "missing required role returned the wrong error"; }

printf 'PASS: rendered client-setup revokes stale/composite roles exactly and preserves required assertions\n'
