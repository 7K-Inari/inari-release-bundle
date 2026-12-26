#!/usr/bin/env bash
# Offline chart/GitOps profile validation. No Kubernetes cluster or secret read is used.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
for tool in helm kubectl yq; do
  command -v "$tool" >/dev/null || { echo "missing required tool: $tool" >&2; exit 1; }
done

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
export HELM_CACHE_HOME="$TMP/helm-cache"
export HELM_CONFIG_HOME="$TMP/helm-config"
export HELM_DATA_HOME="$TMP/helm-data"
mkdir -p "$HELM_CACHE_HOME" "$HELM_CONFIG_HOME" "$HELM_DATA_HOME"

fail() { echo "production profile validation: $*" >&2; exit 1; }
pass() { echo "PASS: $*"; }

render() { # name chart values output
  helm template "$1" "$2" -f "$3" > "$4"
}

check_yq() { # file expression description
  local file="$1" expression="$2" description="$3"
  if ! yq -r "$expression" "$file" | grep -x 'true' >/dev/null; then
    fail "$description (expression: $expression; file: $file)"
  fi
}

# Resolve only the server chart's remaining Redis/Flipt dependencies.
helm repo add bitnami https://charts.bitnami.com/bitnami >/dev/null
helm repo add flipt https://flipt-io.github.io/helm-charts >/dev/null
helm dependency build charts/inari-server >/dev/null

render inari-platform charts/inari-platform charts/inari-platform/values-dev.yaml "$TMP/platform-dev.yaml"
render inari-platform charts/inari-platform charts/inari-platform/values-production.yaml "$TMP/platform-prod.yaml"
render inari-server charts/inari-server charts/inari-server/values-dev.yaml "$TMP/server-dev.yaml"
render inari-server charts/inari-server charts/inari-server/values-production.yaml "$TMP/server-prod.yaml"
render inari-console charts/inari-console charts/inari-console/values-dev.yaml "$TMP/console-dev.yaml"
render inari-console charts/inari-console charts/inari-console/values-production.yaml "$TMP/console-prod.yaml"

# Production CNPG, Keycloak and realm security evidence.
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Cluster") | .spec.instances >= 2' 'CNPG has at least two instances'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Cluster") | .spec.enablePDB == true' 'CNPG PDB management is enabled'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Cluster") | .spec.affinity.podAntiAffinityType == "required"' 'CNPG required anti-affinity'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Cluster") | .spec.plugins[0].isWALArchiver == true' 'CNPG WAL archiving/PITR plugin'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Cluster") | .spec.postgresql.parameters.max_connections == "200"' 'CNPG approved database ceiling'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Keycloak") | .spec.instances >= 2' 'Keycloak has at least two replicas'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Keycloak") | .spec.unsupported.podTemplate.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].topologyKey == "kubernetes.io/hostname"' 'Keycloak required anti-affinity uses a direct PodAffinityTerm'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Keycloak") | .spec.unsupported.podTemplate.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector.matchLabels.app == "keycloak" and .spec.unsupported.podTemplate.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector.matchLabels["app.kubernetes.io/instance"] == "keycloak"' 'Keycloak required anti-affinity matches actual operator pod labels'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Keycloak") | .spec.unsupported.podTemplate.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0] | has("podAffinityTerm") | not' 'Keycloak required anti-affinity has no invalid podAffinityTerm wrapper'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Keycloak") | .spec.hostname.strict == true' 'Keycloak strict stable issuer'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "Keycloak") | .spec.http.tlsSecret == "keycloak-tls"' 'Keycloak external TLS secret'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "PodDisruptionBudget" and .metadata.name == "keycloak") | .spec.minAvailable == 1' 'Keycloak PDB'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "KeycloakRealmImport") | .spec.realm.accessTokenLifespan == 300' 'realm accessTokenLifespan=300'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "KeycloakRealmImport") | [.spec.realm.clients[].attributes["access.token.lifespan"]] | unique | join(",") == "300"' 'every chart-managed client has a 300-second bound'
check_yq "$TMP/platform-prod.yaml" 'select(.kind == "KeycloakRealmImport") | (.spec.realm.users | length) == 0' 'production realm contains no development users'
if grep -Eq 'inari-dev-|BEGIN (RSA |EC |)PRIVATE KEY' "$TMP/platform-prod.yaml"; then
  fail 'production platform output contains development credentials or private keys'
fi
roles="$(yq -r 'select(.kind == "Job") | .spec.template.spec.containers[].args[] | select(contains("ROLES="))' "$TMP/platform-prod.yaml" | sed -n 's/.*ROLES="\([^"]*\)".*/\1/p')"
for required_role in manage-organizations view-organizations query-organizations manage-users view-users query-users manage-clients view-clients query-clients manage-identity-providers view-identity-providers query-groups manage-realm view-realm; do
  [[ " $roles " == *" $required_role "* ]] || fail "reduced Keycloak role $required_role is missing"
done
for forbidden_role in realm-admin impersonation manage-events manage-authorization; do
  [[ " $roles " != *" $forbidden_role "* ]] || fail "forbidden Keycloak role $forbidden_role is assigned"
done
if ! grep -Fq 'select(.name != "create-realm")' "$TMP/platform-prod.yaml" || ! grep -Fq 'length == 1 and .[0].name == "create-realm"' "$TMP/platform-prod.yaml"; then
  fail 'provisioner does not revoke and verify default realm-role mappings'
fi
if ! grep -Fq 'manage-realm is retained only for the backup partial-export endpoint' "$TMP/platform-prod.yaml"; then
  fail 'manage-realm rationale must be limited to partial-export'
fi
pass 'platform production rendering and realm security'

# Server HA, external Redis, worker/gateway configuration and kubeproxy scope.
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | .spec.replicas >= 2' 'server has at least two replicas'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | .spec.strategy.rollingUpdate.maxUnavailable == 1 and .spec.strategy.rollingUpdate.maxSurge == 0' 'server two-node rolling update avoids a surge deadlock'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | .spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution | length > 0' 'server required anti-affinity'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | .spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].topologyKey == "kubernetes.io/hostname"' 'server required anti-affinity uses a direct PodAffinityTerm'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | .spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0] | has("podAffinityTerm") | not' 'server required anti-affinity has no invalid podAffinityTerm wrapper'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | .spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector.matchLabels["app.kubernetes.io/name"] == "inari-server"' 'server required anti-affinity keeps its selector'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_CACHE_BACKEND") | .value == "redis"] | length == 1' 'production shared Redis backend'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_REDIS_URL") | .valueFrom.secretKeyRef.name == "inari-redis"] | length == 1' 'Redis URL uses an external secret'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_AGENT_INSTANCE_ID") | .valueFrom.fieldRef.fieldPath == "metadata.uid"] | length == 1' 'agent identity uses pod UID'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_DB_POOL_MAX_CONNS") | .value == "20"] | length == 1' 'server pool budget is 20'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_KEYCLOAK_ACCESS_TOKEN_LIFESPAN_SECONDS") | .value == "300"] | length == 1' 'expected Keycloak token lifetime is 300'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_AUDIT_HOT_RETENTION_AGE") | .value == "720h"] | length == 1' 'production audit hot policy is explicit'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_CREDENTIAL_KEK") | .valueFrom.secretKeyRef.name == "inari-credentials"] | length == 1' 'credential KEK uses an external secret'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server-kubeproxy") | .spec.replicas == 1' 'kubeproxy remains one replica'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | .spec.groups[0].rules | length >= 6' 'production metric alerts render'
if grep -Eq 'INARI_NATS|nats:' "$TMP/server-prod.yaml"; then fail 'server production output contains NATS wiring'; fi
pass 'server production rendering and kubeproxy exception'

# Console HA and HTTPS.
check_yq "$TMP/console-prod.yaml" 'select(.kind == "Deployment") | .spec.replicas >= 2' 'console has at least two replicas'
check_yq "$TMP/console-prod.yaml" 'select(.kind == "Deployment") | .spec.strategy.rollingUpdate.maxUnavailable == 1 and .spec.strategy.rollingUpdate.maxSurge == 0' 'console two-node rolling update avoids a surge deadlock'
check_yq "$TMP/console-prod.yaml" 'select(.kind == "Deployment") | .spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution | length > 0' 'console required anti-affinity'
check_yq "$TMP/console-prod.yaml" 'select(.kind == "Deployment") | .spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].topologyKey == "kubernetes.io/hostname"' 'console required anti-affinity uses a direct PodAffinityTerm'
check_yq "$TMP/console-prod.yaml" 'select(.kind == "Deployment") | .spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0] | has("podAffinityTerm") | not' 'console required anti-affinity has no invalid podAffinityTerm wrapper'
check_yq "$TMP/console-prod.yaml" 'select(.kind == "Deployment") | [.spec.template.spec.initContainers[0].env[] | select(.name == "KEYCLOAK_URL") | .value == "https://auth.example.org"] | length == 1' 'console uses an HTTPS issuer'
pass 'console production rendering'

# Build both GitOps profiles and extract the production OpenFGA values.
kubectl kustomize profiles/development > "$TMP/gitops-dev.yaml"
kubectl kustomize profiles/production > "$TMP/gitops-prod.yaml"
for app in platform-config openfga inari-server inari-console; do
  check_yq "$TMP/gitops-prod.yaml" "select(.metadata.name == \"$app\") | .metadata.annotations[\"inari.io/profile\"] == \"production\"" "$app selects the production overlay"
done
yq 'select(.metadata.name == "openfga") | .spec.source.helm.valuesObject' "$TMP/gitops-prod.yaml" > "$TMP/openfga-prod-values.yaml"
yq 'select(.metadata.name == "inari-server") | .spec.source.helm.valuesObject' "$TMP/gitops-prod.yaml" > "$TMP/server-gitops-prod-values.yaml"
render inari-server charts/inari-server "$TMP/server-gitops-prod-values.yaml" "$TMP/server-gitops-prod.yaml"
check_yq "$TMP/server-gitops-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_CREDENTIAL_KEK") | .valueFrom.secretKeyRef.name == "inari-credentials"] | length == 1' 'GitOps production server renders its credential KEK'

validate_openfga() { # merged values file
  local values="$1"
  [[ "$(yq -r '.replicaCount >= 2' "$values")" == true ]] || { echo 'OpenFGA must have at least 2 replicas' >&2; return 1; }
  [[ "$(yq -r '.datastore.engine == "postgres"' "$values")" == true ]] || { echo 'OpenFGA datastore must be postgres' >&2; return 1; }
  [[ -n "$(yq -r '.datastore.existingSecret // ""' "$values")" ]] || { echo 'OpenFGA existingSecret is required' >&2; return 1; }
  [[ -z "$(yq -r '.datastore.uri // ""' "$values")" ]] || { echo 'OpenFGA inline datastore URI is forbidden' >&2; return 1; }
  [[ "$(yq -r '.deploymentStrategy.rollingUpdate.maxUnavailable | tostring' "$values")" == 1 ]] || { echo 'OpenFGA maxUnavailable must be 1 for two-node rolling updates' >&2; return 1; }
  [[ "$(yq -r '.deploymentStrategy.rollingUpdate.maxSurge | tostring' "$values")" == 0 ]] || { echo 'OpenFGA maxSurge must be 0 with required anti-affinity' >&2; return 1; }
  [[ "$(yq -r '.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution | length > 0' "$values")" == true ]] || { echo 'OpenFGA required anti-affinity is missing' >&2; return 1; }
  [[ "$(yq -r '.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].topologyKey == "kubernetes.io/hostname"' "$values")" == true ]] || { echo 'OpenFGA required anti-affinity must use a direct PodAffinityTerm' >&2; return 1; }
  [[ "$(yq -r '.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0] | has("podAffinityTerm") | not' "$values")" == true ]] || { echo 'OpenFGA required anti-affinity has an invalid podAffinityTerm wrapper' >&2; return 1; }
  [[ "$(yq -r '[.extraObjects[] | select(.kind == "PodDisruptionBudget")] | length > 0' "$values")" == true ]] || { echo 'OpenFGA PDB is missing' >&2; return 1; }
}
validate_openfga "$TMP/openfga-prod-values.yaml"
helm template openfga openfga --repo https://openfga.github.io/helm-charts --version 0.3.19 -f "$TMP/openfga-prod-values.yaml" > "$TMP/openfga-prod.yaml"
check_yq "$TMP/openfga-prod.yaml" 'select(.kind == "Deployment") | .spec.replicas == 2' 'OpenFGA renders two replicas'
check_yq "$TMP/openfga-prod.yaml" 'select(.kind == "Deployment") | .spec.strategy.rollingUpdate.maxUnavailable == 1 and .spec.strategy.rollingUpdate.maxSurge == 0' 'OpenFGA two-node rolling update avoids a surge deadlock'
check_yq "$TMP/openfga-prod.yaml" 'select(.kind == "Deployment") | .spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].topologyKey == "kubernetes.io/hostname"' 'OpenFGA renders a direct required PodAffinityTerm'
check_yq "$TMP/openfga-prod.yaml" 'select(.kind == "PodDisruptionBudget") | .spec.minAvailable == 1' 'OpenFGA PDB renders through extraObjects'
pass 'GitOps profiles and OpenFGA production rendering'

# Every negative case must fail for its declared reason.
yq -r '.cases[] | [.name, .chart, .fixture, .expect] | @tsv' scripts/testdata/production-profiles/cases.yaml |
while IFS=$'\t' read -r name chart fixture expected; do
  error="$TMP/$name.err"
  output="$TMP/$name.out"
  if [[ "$chart" == openfga ]]; then
    yq eval-all 'select(fileIndex == 0) * select(fileIndex == 1)' "$TMP/openfga-prod-values.yaml" "scripts/testdata/production-profiles/$fixture" > "$TMP/$name-values.yaml"
    if validate_openfga "$TMP/$name-values.yaml" >"$output" 2>"$error"; then
      fail "$name unexpectedly passed OpenFGA validation"
    fi
  else
    case "$chart" in
      platform) chart_path=charts/inari-platform; values=charts/inari-platform/values-production.yaml ;;
      server) chart_path=charts/inari-server; values=charts/inari-server/values-production.yaml ;;
      console) chart_path=charts/inari-console; values=charts/inari-console/values-production.yaml ;;
      *) fail "unknown chart $chart for $name" ;;
    esac
    if helm template "$chart" "$chart_path" -f "$values" -f "scripts/testdata/production-profiles/$fixture" >"$output" 2>"$error"; then
      fail "$name unexpectedly rendered"
    fi
  fi
  if ! grep -qiF "$expected" "$error"; then
    cat "$error" >&2
    fail "$name failed for an unrelated reason; expected $expected"
  fi
  echo "PASS negative: $name"
done

scripts/test-keycloak-client-setup.sh

echo 'All development, production, GitOps and negative profile checks passed.'
