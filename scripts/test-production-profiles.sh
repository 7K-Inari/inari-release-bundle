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

fail_if_yq_match() { # file expression description
  local file="$1" expression="$2" description="$3"
  if yq -r "$expression" "$file" | grep -q '.'; then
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

# Phase 1 private server metrics exposure and opt-in integrations.
check_yq "$TMP/server-dev.yaml" 'select(.kind == "Service" and .metadata.name == "inari-server-metrics") | .spec.type == "ClusterIP" and .spec.ports[0].name == "metrics" and .spec.ports[0].port == 9090 and .spec.ports[0].targetPort == "metrics"' 'default server metrics Service is ClusterIP-only on named port 9090'
check_yq "$TMP/server-dev.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].ports[] | select(.name == "metrics" and .containerPort == 9090)] | length == 1' 'server container exposes the named metrics port'
check_yq "$TMP/server-dev.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_METRICS_ADDR" and .value == ":9090")] | length == 1' 'server metrics listener defaults to :9090'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_DEPLOYMENT_ENVIRONMENT" and .value == "production")] | length == 1' 'production OTel environment is explicit'
fail_if_yq_match "$TMP/server-dev.yaml" 'select(.kind == "ServiceMonitor" or .kind == "NetworkPolicy" or .kind == "PrometheusRule") | .kind' 'development monitoring integrations must remain disabled'
fail_if_yq_match "$TMP/server-dev.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server").spec.template.spec.containers[0].env[] | select(.name == "OTEL_EXPORTER_OTLP_ENDPOINT") | .name' 'OTLP must be disabled without an endpoint'
for rendered in "$TMP/server-dev.yaml" "$TMP/server-prod.yaml"; do
  fail_if_yq_match "$rendered" 'select(.kind == "HTTPRoute").spec.rules[].backendRefs[] | select(.port == 9090 or .name == "inari-server-metrics") | .name' 'catch-all public HTTPRoutes must never reference the metrics listener'
done
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAPIAvailabilityLow" or .alert == "InariAPIReadLatencyHigh" or .alert == "InariAgentRegistrationAvailabilityLow" or .alert == "InariAgentStreamAvailabilityLow")] | length == 4' 'API and registration/stream SLIs render as separate technical alerts'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAPIAvailabilityLow") | .expr as $expr | select(($expr | contains("http_server_request_duration_seconds_count")) and ($expr | contains("success|quality|error")) and ($expr | contains("service_name=\"inari-server\"")) and ($expr | contains("* 300 >= 30")) and ($expr | contains("http_request_method") | not))] | length == 1' 'API availability uses histogram counts, 30-event gates, and no method exclusion'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAPIReadLatencyHigh") | .expr as $expr | select(($expr | contains("histogram_quantile(0.95")) and ($expr | contains("_bucket")) and ($expr | contains("by (le)")) and ($expr | contains("* 300 >= 30")))] | length == 1' 'API latency aggregates histogram buckets before quantiles'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAgentRegistrationAvailabilityLow" or .alert == "InariAgentStreamAvailabilityLow") | .expr as $expr | select(($expr | contains("success|error")) and ($expr | contains("service_name=\"inari-server\"")) and ($expr | contains("* 300 >= 30")))] | length == 2' 'registration and stream SLIs are service-aware and independently gated'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.record == "inari:agent_sessions_active:max") | .expr as $expr | select(($expr | contains("max(inari_agent_sessions_active{service_name=\"inari-server\"})")) and ($expr | contains("sessions_local") | not) and ($expr | contains("sum(") | not))] | length == 1' 'global agent sessions use max-only DB-backed state'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAgentCommandAvailabilityLow" or .alert == "InariAgentIngestionAvailabilityLow") | .expr as $expr | select(($expr | contains("service_name=\"inari-server\"")) and ($expr | contains("success|error")) and ($expr | contains("* 300 >= 30")))] | length == 2' 'command and ingestion availability are independent service-aware gated SLIs'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAgentCommandAvailabilityLow") | .expr as $expr | select(($expr | contains("inari_agent_command_roundtrip_duration_seconds_count")) and ($expr | contains("stage=\"total\"")) and ($expr | contains("by (operation)")) and ($expr | contains("inari_agent_sync_duration") | not))] | length == 1' 'command availability uses only total roundtrip observations by operation'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAgentIngestionAvailabilityLow") | .expr as $expr | select(($expr | contains("inari_agent_sync_duration_seconds_count")) and ($expr | contains("scope=\"gateway\"")) and ($expr | contains("command_roundtrip") | not))] | length == 1' 'ingestion availability uses only gateway sync observations'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAgentCommandRoundtripP95High" or .alert == "InariAgentCommandRoundtripP99High" or .alert == "InariOutboxDeliveryP95High") | .expr as $expr | select(($expr | contains("histogram_quantile(")) and ($expr | contains("_bucket")) and ($expr | contains("by (le,")) and ($expr | contains("* 300 >= 30")))] | length == 3' 'W3 latency alerts aggregate buckets by labels with sample gates'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariOutboxOldestUndeliveredHigh" or .alert == "InariOutboxDrainSlow") | .expr as $expr | select(($expr | contains("max(inari_outbox_delivery_oldest_age_seconds{service_name=\"inari-server\"}) by (handler)")))] | length == 2' 'outbox oldest age and drain use max by handler'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariAuthorizationReconciliationStale") | .expr as $expr | select(($expr | contains("max(time() - inari_authz_reconciliation_last_success_timestamp_seconds{service_name=\"inari-server\"})")))] | length == 1' 'authorization staleness uses service-aware cross-pod max'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[].rules[] | select(.alert == "InariOutboxDeadLettersPresent" or .alert == "InariOutboxReplayFailed" or .alert == "InariAgentSessionRenewalFailing" or .alert == "InariDatabasePoolNearSaturation") | .expr as $expr | select($expr | contains("service_name=\"inari-server\""))] | length == 4' 'existing outbox, renewal, and DB-pool alerts remain server-scoped'
if grep -Eq 'inari_db_pool_acquire_count|inari_db_pool_empty_acquires[^_]|inari_db_pool_canceled_acquires[^_]' "$TMP/server-prod.yaml"; then fail 'server rules contain an old DB-pool metric name'; fi

yq '.service.type = "LoadBalancer" | .kubeproxy.service.type = "LoadBalancer"' charts/inari-server/values-production.yaml > "$TMP/server-lb-values.yaml"
render inari-server charts/inari-server "$TMP/server-lb-values.yaml" "$TMP/server-lb.yaml"
check_yq "$TMP/server-lb.yaml" 'select(.kind == "Service" and .metadata.name == "inari-server-metrics") | .spec.type == "ClusterIP"' 'application LoadBalancer cannot expose the separate metrics Service'
fail_if_yq_match "$TMP/server-lb.yaml" 'select(.kind == "HTTPRoute").spec.rules[].backendRefs[] | select(.port == 9090 or .name == "inari-server-metrics") | .name' 'LoadBalancer and catch-all routes must preserve metrics isolation'

# A maximum-length Helm release name must not truncate the metrics Service to
# the existing kubeproxy application Service name.
long_release="inari-server-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
render "$long_release" charts/inari-server charts/inari-server/values-dev.yaml "$TMP/server-long-name.yaml"
if [[ "$(yq eval-all -r '[select(.kind == "Service") | .metadata.name] | length == (unique | length)' "$TMP/server-long-name.yaml")" != true ]]; then
  fail 'long release name creates duplicate Service names'
fi

yq '.monitoring.serviceMonitor.enabled = true | .monitoring.networkPolicy.enabled = true | .monitoring.networkPolicy.namespaceSelector.matchLabels."kubernetes.io/metadata.name" = "monitoring" | .monitoring.networkPolicy.podSelector.matchLabels."app.kubernetes.io/name" = "prometheus" | .monitoring.otlp.endpoint = "http://otel-example:4318"' charts/inari-server/values-dev.yaml > "$TMP/server-metrics-opt-in-values.yaml"
render inari-server charts/inari-server "$TMP/server-metrics-opt-in-values.yaml" "$TMP/server-metrics-opt-in.yaml"
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "ServiceMonitor") | .spec.selector.matchLabels."app.kubernetes.io/component" == "metrics" and .spec.endpoints[0].port == "metrics" and .spec.endpoints[0].path == "/metrics"' 'opt-in ServiceMonitor scrapes only the metrics Service'
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "NetworkPolicy") | .spec.podSelector.matchLabels."app.kubernetes.io/name" == "inari-server" and (.spec.policyTypes | length == 1) and .spec.policyTypes[0] == "Ingress" and (.spec.ingress | length == 2) and (.spec | has("egress") | not)' 'metrics NetworkPolicy preserves application ingress and has no egress isolation'
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "NetworkPolicy") | .spec.ingress[1].from[0].namespaceSelector.matchLabels."kubernetes.io/metadata.name" == "monitoring" and .spec.ingress[1].from[0].podSelector.matchLabels."app.kubernetes.io/name" == "prometheus" and .spec.ingress[1].ports[0].port == 9090' 'only the configured monitoring consumer can reach metrics ingress'
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "OTEL_EXPORTER_OTLP_ENDPOINT" and .value == "http://otel-example:4318")] | length == 1' 'optional OTLP endpoint renders without provisioning a backend'
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "NetworkPolicy") | .spec.ingress[0].ports[0].port == "http" and (.spec.ingress[0] | has("from") | not)' 'application ingress remains unrestricted by the opt-in metrics policy'
fail_if_yq_match "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "OpenTelemetryCollector" or .kind == "Prometheus" or .kind == "Grafana" or .kind == "Alertmanager") | .kind' 'chart must not install a monitoring backend'
if helm template inari-server charts/inari-server -f charts/inari-server/values-dev.yaml --set monitoring.networkPolicy.enabled=true > "$TMP/server-metrics-invalid.out" 2> "$TMP/server-metrics-invalid.err"; then
  fail 'metrics NetworkPolicy with empty consumer selectors unexpectedly rendered'
fi
if ! grep -qi 'namespaceSelector and podSelector' "$TMP/server-metrics-invalid.err"; then
  cat "$TMP/server-metrics-invalid.err" >&2
  fail 'metrics NetworkPolicy rejected for an unrelated reason'
fi
pass 'server private metrics and optional monitoring integrations'

# Phase 2 kubeproxy private metrics and measurement-only integrations.
check_yq "$TMP/server-dev.yaml" 'select(.kind == "Service" and .metadata.name == "inari-server-kubeproxy-metrics") | .spec.type == "ClusterIP" and .spec.ports[0].name == "metrics" and .spec.ports[0].port == 9090 and .spec.ports[0].targetPort == "metrics"' 'default kubeproxy metrics Service is ClusterIP-only on named port 9090'
check_yq "$TMP/server-dev.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server-kubeproxy") | [.spec.template.spec.containers[0].ports[] | select(.name == "metrics" and .containerPort == 9090)] | length == 1' 'kubeproxy container exposes the named metrics port'
check_yq "$TMP/server-dev.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server-kubeproxy") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_METRICS_ADDR" and .value == ":9090")] | length == 1' 'kubeproxy metrics listener defaults to :9090'
check_yq "$TMP/server-dev.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server-kubeproxy") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_DEPLOYMENT_ENVIRONMENT" and .value == "development")] | length == 1' 'kubeproxy deployment environment is explicit'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server-kubeproxy") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_DEPLOYMENT_ENVIRONMENT" and .value == "production")] | length == 1' 'production kubeproxy OTel environment is explicit'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server-kubeproxy") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_AGENT_INSTANCE_ID" and .valueFrom.fieldRef.fieldPath == "metadata.uid")] | length == 1' 'kubeproxy deployment instance uses pod UID'
for rendered in "$TMP/server-dev.yaml" "$TMP/server-prod.yaml" "$TMP/server-lb.yaml"; do
  check_yq "$rendered" 'select(.kind == "Service" and .metadata.name == "inari-server-kubeproxy-metrics") | .spec.type == "ClusterIP"' 'application LoadBalancer cannot expose kubeproxy metrics Service'
  check_yq "$rendered" 'select(.kind == "Service" and .metadata.name == "inari-server-kubeproxy") | (.spec.ports | length) == 1 and .spec.ports[0].name == "http" and .spec.ports[0].port == 8090' 'kubeproxy application Service exposes only the existing application port'
  fail_if_yq_match "$rendered" 'select(.kind == "HTTPRoute").spec.rules[].backendRefs[] | select(.port == 9090 or .name == "inari-server-kubeproxy-metrics") | .name' 'public HTTPRoutes must never reference kubeproxy metrics'
  fail_if_yq_match "$rendered" 'select(.kind == "HTTPRoute").spec.rules[].matches[]?.path.value | select(. == "/metrics")' 'public HTTPRoutes must not declare a metrics path'
done
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "ServiceMonitor" and .metadata.name == "inari-server-kubeproxy-metrics") | .spec.selector.matchLabels."app.kubernetes.io/component" == "kubeproxy-metrics" and .spec.endpoints[0].port == "metrics" and .spec.endpoints[0].path == "/metrics"' 'opt-in kubeproxy ServiceMonitor scrapes only its private metrics Service'
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "NetworkPolicy" and .metadata.name == "inari-server-kubeproxy-metrics") | .spec.podSelector.matchLabels."app.kubernetes.io/component" == "inari-kubeproxy" and (.spec.policyTypes | length == 1) and .spec.policyTypes[0] == "Ingress" and (.spec | has("egress") | not)' 'kubeproxy metrics NetworkPolicy is ingress-only and selects only kubeproxy pods'
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "NetworkPolicy" and .metadata.name == "inari-server-kubeproxy-metrics") | .spec.ingress[0].ports[0].port == "http" and (.spec.ingress[0] | has("from") | not)' 'kubeproxy application and tunnel ingress remains unrestricted'
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "NetworkPolicy" and .metadata.name == "inari-server-kubeproxy-metrics") | .spec.ingress[1].from[0].namespaceSelector.matchLabels."kubernetes.io/metadata.name" == "monitoring" and .spec.ingress[1].from[0].podSelector.matchLabels."app.kubernetes.io/name" == "prometheus" and .spec.ingress[1].ports[0].port == 9090' 'only the configured monitoring consumer can scrape kubeproxy metrics'
check_yq "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server-kubeproxy") | [.spec.template.spec.containers[0].env[] | select(.name == "OTEL_EXPORTER_OTLP_ENDPOINT" and .value == "http://otel-example:4318")] | length == 1' 'optional kubeproxy OTLP endpoint renders without provisioning a backend'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[] | select(.name == "inari-kubeproxy-measurement") | .rules[]] | length == 3' 'kubeproxy renders exactly three measurement-only recording rules'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[] | select(.name == "inari-kubeproxy-measurement") | .rules[] | select(has("alert"))] | length == 0' 'kubeproxy measurement group contains no availability alerts'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[] | select(.name == "inari-kubeproxy-measurement") | .rules[] | select(.labels.evaluation == "measurement_only" and .labels.slo_id == "kubectl-relay-measurement")] | length == 3' 'kubeproxy recording rules retain measurement-only scope'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[] | select(.name == "inari-kubeproxy-measurement") | .rules[] | select(.labels.query_id == "query-kubeproxy-open-p95") | .expr as $expr | select(($expr | contains("histogram_quantile(0.95")) and ($expr | contains("_bucket")) and ($expr | contains("by (le)")))] | length == 1' 'kubeproxy open p95 aggregates histogram buckets'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[] | select(.name == "inari-kubeproxy-measurement") | .rules[] | select(.labels.query_id == "query-kubeproxy-active") | .expr as $expr | select($expr == "max(inari_kubeproxy_connections_active{service_name=\"inari-kubeproxy\"})")] | length == 1' 'kubeproxy active connections use max current state'
check_yq "$TMP/server-prod.yaml" 'select(.kind == "PrometheusRule") | [.spec.groups[] | select(.name == "inari-kubeproxy-measurement") | .rules[] | select(.labels.query_id == "query-kubeproxy-heartbeat-rate") | .expr as $expr | select($expr == "sum(rate(inari_kubeproxy_tunnel_heartbeat_failures_total{service_name=\"inari-kubeproxy\"}[5m]))")] | length == 1' 'kubeproxy heartbeat failures use a bounded rate query'
if yq -r 'select(.kind == "PrometheusRule").spec.groups[] | select(.name == "inari-kubeproxy-measurement")' "$TMP/server-prod.yaml" | grep -Eq '0\.999|99\.9|availability'; then
  fail 'kubeproxy rules contain a numeric availability SLO'
fi

yq '.kubeproxy.enabled = false' charts/inari-server/values-dev.yaml > "$TMP/server-no-kubeproxy-values.yaml"
render inari-server charts/inari-server "$TMP/server-no-kubeproxy-values.yaml" "$TMP/server-no-kubeproxy.yaml"
fail_if_yq_match "$TMP/server-no-kubeproxy.yaml" 'select(.metadata.name == "inari-server-kubeproxy-metrics") | .kind' 'disabled kubeproxy must not render metrics integrations'
check_yq "$TMP/server-no-kubeproxy.yaml" 'select(.kind == "Service" and .metadata.name == "inari-server-metrics") | .spec.type == "ClusterIP"' 'disabled kubeproxy preserves the merged server metrics Service'
fail_if_yq_match "$TMP/server-metrics-opt-in.yaml" 'select(.kind == "OpenTelemetryCollector" or .kind == "Prometheus" or .kind == "Grafana" or .kind == "Alertmanager") | .kind' 'kubeproxy integrations must not install a monitoring backend'
pass 'kubeproxy private metrics and measurement-only integrations'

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
check_yq "$TMP/server-gitops-prod.yaml" 'select(.kind == "Deployment" and .metadata.name == "inari-server") | [.spec.template.spec.containers[0].env[] | select(.name == "INARI_DEPLOYMENT_ENVIRONMENT" and .value == "production")] | length == 1' 'GitOps production profile supplies the production OTel environment'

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
