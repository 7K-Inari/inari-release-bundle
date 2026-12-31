#!/usr/bin/env bash
# Shared helpers for Inari platform scripts.

set -euo pipefail

log()  { printf '\033[1;34m[inari]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[inari:warn]\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31m[inari:error]\033[0m %s\n' "$*" >&2; exit 1; }

require() {
  local missing=()
  for cmd in "$@"; do
    command -v "$cmd" >/dev/null 2>&1 || missing+=("$cmd")
  done
  ((${#missing[@]} == 0)) || die "missing required tools: ${missing[*]}"
}

# Defaults shared by all scripts; override via env.
KIND_CLUSTER_NAME="${KIND_CLUSTER_NAME:-inari-platform}"
NAMESPACE="${NAMESPACE:-inari}"
RELEASE="${RELEASE:-inari}"
CHART_DIR="${CHART_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../../charts/inari-platform" && pwd)}"
GITOPS_DIR="${GITOPS_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../../gitops" && pwd)}"
PG_CLUSTER="${PG_CLUSTER:-postgresql}"

kubectl_ns() { kubectl --namespace "$NAMESPACE" "$@"; }

# Wait helpers ---------------------------------------------------------------

wait_deployment() { # name timeout
  log "waiting for deployment/$1"
  kubectl_ns rollout status "deployment/$1" --timeout="${2:-300s}"
}

wait_statefulset() {
  log "waiting for statefulset/$1"
  kubectl_ns rollout status "statefulset/$1" --timeout="${2:-300s}"
}

wait_cnpg_cluster() { # cluster timeout
  log "waiting for CNPG cluster $1"
  local deadline=$((SECONDS + ${2:-600}))
  while (( SECONDS < deadline )); do
    local phase
    phase=$(kubectl_ns get cluster.postgresql.cnpg.io "$1" \
      -o jsonpath='{.status.phase}' 2>/dev/null || true)
    if [[ "$phase" == "Cluster in healthy state" ]]; then
      log "CNPG cluster $1 is healthy"
      return 0
    fi
    sleep 5
  done
  die "CNPG cluster $1 did not become healthy in time (last phase: ${phase:-unknown})"
}

# Primary pod of a CNPG cluster.
pg_primary_pod() {
  kubectl_ns get pod -l "cnpg.io/cluster=${PG_CLUSTER},cnpg.io/instanceRole=primary" \
    -o jsonpath='{.items[0].metadata.name}'
}

pg_exec() { # args... — run psql on the CNPG primary as the postgres user
  local pod
  pod=$(pg_primary_pod)
  [[ -n "$pod" ]] || die "no CNPG primary pod found for cluster ${PG_CLUSTER}"
  kubectl_ns exec -i "$pod" -c postgres -- psql -U postgres "$@"
}

pg_dump_db() { # db outfile — plain-format pg_dump from the CNPG primary
  local pod
  pod=$(pg_primary_pod)
  [[ -n "$pod" ]] || die "no CNPG primary pod found for cluster ${PG_CLUSTER}"
  kubectl_ns exec "$pod" -c postgres -- \
    pg_dump -U postgres --clean --if-exists --no-owner --no-privileges "$1" > "$2"
}

# Self-contained day-0 smoke assertions. Bootstrap must never require Inari,
# a sibling checkout, or a second assertion framework to install Inari.
verify_stack_bootstrap() {
  require kubectl
  wait_statefulset keycloak 600s
  wait_deployment openfga 300s
  wait_cnpg_cluster "$PG_CLUSTER" 600

  local instances ready
  instances=$(kubectl_ns get cluster.postgresql.cnpg.io "$PG_CLUSTER" -o jsonpath='{.spec.instances}')
  ready=$(kubectl_ns get cluster.postgresql.cnpg.io "$PG_CLUSTER" -o jsonpath='{.status.readyInstances}')
  [[ "$instances" = "$ready" && -n "$instances" ]] \
    || die "CNPG cluster $PG_CLUSTER has $ready/$instances ready instances"

  kubectl_ns wait --for=condition=Ready keycloak.k8s.keycloak.org/keycloak --timeout=300s
  kubectl_ns wait --for=condition=Done keycloakrealmimport.k8s.keycloak.org/inari-realm-inari --timeout=300s

  local expected_range expected_recommended actual_range actual_recommended
  expected_range=$(sed -n '/^agent:/,/^[^[:space:]]/p' "$CHART_DIR/values.yaml" \
    | sed -n 's/^  supportedRange:[[:space:]]*"\([^"]*\)".*$/\1/p' | head -1)
  expected_recommended=$(sed -n '/^agent:/,/^[^[:space:]]/p' "$CHART_DIR/values.yaml" \
    | sed -n 's/^  recommended:[[:space:]]*"\([^"]*\)".*$/\1/p' | head -1)
  actual_range=$(kubectl_ns get configmap inari-agent-compat -o jsonpath='{.data.supportedRange}')
  actual_recommended=$(kubectl_ns get configmap inari-agent-compat -o jsonpath='{.data.recommended}')
  [[ -n "$expected_range" && "$actual_range" = "$expected_range" ]] \
    || die "agent supportedRange does not match the platform chart"
  [[ -n "$expected_recommended" && "$actual_recommended" = "$expected_recommended" ]] \
    || die "agent recommendation does not match the platform chart"

  local databases expected_databases
  databases=$(pg_exec -Atc "SELECT datname FROM pg_database WHERE datname IN ('inari','keycloak','openfga') ORDER BY 1")
  expected_databases=$(printf 'inari\nkeycloak\nopenfga')
  [[ "$databases" = "$expected_databases" ]] \
    || die "expected databases inari/keycloak/openfga, got: ${databases:-<none>}"

  kubectl_ns run "inari-verify-realm-$$" --rm -i --restart=Never \
    --image=curlimages/curl:8.10.1 --quiet -- \
    -fsS --retry 30 --retry-delay 5 --retry-all-errors \
    http://keycloak-service:8080/realms/inari >/dev/null

  local theme_properties theme_mount login_html css_path
  theme_properties=$(kubectl_ns get configmap platform-config-inari-platform-login-theme \
    -o 'jsonpath={.data.theme\.properties}')
  printf '%s' "$theme_properties" | grep -Fq 'parent=keycloak.v2' \
    || die "Inari login theme ConfigMap has the wrong parent theme"
  theme_mount=$(kubectl_ns get statefulset keycloak \
    -o 'jsonpath={.spec.template.spec.containers[0].volumeMounts[?(@.name=="inari-login-theme")].mountPath}')
  [[ "$theme_mount" = "/opt/keycloak/themes/inari" ]] \
    || die "Keycloak is missing the Inari login theme mount"

  login_html=$(kubectl_ns run "inari-verify-theme-$$" --rm -i --restart=Never \
    --image=curlimages/curl:8.10.1 --quiet -- \
    -fsS --retry 12 --retry-delay 5 --retry-all-errors \
    'http://keycloak-service:8080/realms/inari/protocol/openid-connect/auth?client_id=inari-ui&redirect_uri=http://localhost:5173/&response_type=code&scope=openid')
  css_path=$(printf '%s\n' "$login_html" \
    | sed -n 's/.*href="\([^"]*\/css\/inari\.css\)".*/\1/p' | head -1)
  [[ "$css_path" == /resources/*/login/inari/css/inari.css ]] \
    || die "OIDC login page does not reference the Inari theme stylesheet"
  kubectl_ns run "inari-verify-theme-css-$$" --rm -i --restart=Never \
    --image=curlimages/curl:8.10.1 --quiet -- \
    -fsS --retry 12 --retry-delay 5 --retry-all-errors \
    "http://keycloak-service:8080${css_path}" >/dev/null

  kubectl_ns run "inari-verify-openfga-$$" --rm -i --restart=Never \
    --image=curlimages/curl:8.10.1 --quiet -- \
    -fsS --retry 12 --retry-delay 5 --retry-all-errors \
    http://openfga:8080/healthz >/dev/null
}

verify_stack_dr() {
  require kubectl jq
  local realms tables
  realms=$(pg_exec -d keycloak -v ON_ERROR_STOP=1 -Atc "SELECT count(*) FROM realm WHERE name='inari'")
  [[ "$realms" = "1" ]] || die "expected one restored Keycloak realm row, got ${realms:-<none>}"
  tables=$(pg_exec -d inari -v ON_ERROR_STOP=1 -Atc "SELECT count(*) FROM pg_tables WHERE schemaname='public'")
  [[ "$tables" =~ ^[0-9]+$ && "$tables" -gt 0 ]] || die "no public application tables after restore"
  if ! ops_job_exec "verify-openfga-$$" "" "" "" /dev/null -- \
    'curl -fsS --max-time 20 http://openfga:8080/stores' \
    | jq -e -s 'length == 1 and any(.[0].stores[]?; .name == "inari")' >/dev/null; then
    die "OpenFGA store 'inari' missing after restore"
  fi
}

verify_stack() { # bootstrap and/or dr
  local set
  for set in "$@"; do
    log "verifying stack ($set)"
    case "$set" in
      bootstrap) verify_stack_bootstrap ;;
      dr) verify_stack_dr ;;
      *) die "unknown stack verification set: $set" ;;
    esac
  done
  log "smoke check passed: platform stack is healthy"
}

# Pinned, restricted operations Job used for in-cluster HTTP. Credentials are
# referenced by name/key only and never rendered into the manifest values.
OPS_IMAGE="curlimages/curl:8.10.1@sha256:d9b4541e214bcd85196d6e92e2753ac6d0ea699f0af5741f8c6cccbfcf00ef4b"

ops_job_exec() { # name secret id-key secret-key input -- command
  local name="$1" secret="$2" id_key="$3" secret_key="$4" input="$5"
  shift 5
  [[ "$1" == "--" ]] || die "ops_job_exec requires -- before the command"
  shift
  local command="$1" pod rc=0
  local manifest
  manifest=$(mktemp)
  chmod 600 "$manifest"
  {
    printf 'apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: %s\nspec:\n  backoffLimit: 0\n  activeDeadlineSeconds: 180\n  ttlSecondsAfterFinished: 30\n  template:\n    spec:\n      restartPolicy: Never\n      automountServiceAccountToken: false\n      securityContext:\n        runAsNonRoot: true\n        runAsUser: 10001\n        runAsGroup: 10001\n        fsGroup: 10001\n        seccompProfile:\n          type: RuntimeDefault\n      containers:\n        - name: operations\n          image: %s\n          imagePullPolicy: IfNotPresent\n          command: ["/bin/sh", "-c", "sleep 180"]\n          securityContext:\n            allowPrivilegeEscalation: false\n            readOnlyRootFilesystem: true\n            capabilities:\n              drop: ["ALL"]\n          volumeMounts:\n            - name: scratch\n              mountPath: /tmp\n' "$name" "$OPS_IMAGE"
    if [[ -n "$secret" ]]; then
      printf '          env:\n            - name: OPS_CLIENT_ID\n              valueFrom:\n                secretKeyRef:\n                  name: %s\n                  key: %s\n            - name: OPS_CLIENT_SECRET\n              valueFrom:\n                secretKeyRef:\n                  name: %s\n                  key: %s\n' "$secret" "$id_key" "$secret" "$secret_key"
    fi
    printf '      volumes:\n        - name: scratch\n          emptyDir: {}\n'
  } > "$manifest"
  kubectl_ns apply -f "$manifest" >/dev/null
  rm -f "$manifest"
  pod=$(kubectl_ns get pod -l "job-name=$name" -o jsonpath='{.items[0].metadata.name}')
  [[ -n "$pod" ]] || die "operations Job $name did not create a pod"
  if ! kubectl_ns wait --for=condition=Ready "pod/$pod" --timeout=120s >/dev/null; then
    kubectl_ns delete job "$name" --wait=false >/dev/null 2>&1 || true
    die "operations Job $name did not become ready"
  fi
  if [[ "$input" != "/dev/null" ]]; then
    kubectl_ns cp "$input" "$pod":/tmp/input.json || rc=$?
  fi
  if (( rc == 0 )); then
    kubectl_ns exec "$pod" -- /bin/sh -c "$command" || rc=$?
  fi
  kubectl_ns delete job "$name" --wait=false >/dev/null 2>&1 || true
  return "$rc"
}

dr_rpo_seconds() { # incident sentinel
  local incident="$1" sentinel="$2" delta
  [[ "$incident" =~ ^[0-9]+$ && "$sentinel" =~ ^[0-9]+$ ]] || return 1
  (( sentinel <= incident )) || return 1
  delta=$((incident - sentinel))
  (( delta >= 0 && delta <= 300 )) || return 1
  printf '%s\n' "$delta"
}

dr_validate_recovery_evidence() { # evidence.json incident-epoch -> target sentinel wal rpo
  local path="$1" incident="$2" fields target sentinel wal rpo
  [[ "$incident" =~ ^[0-9]+$ && -f "$path" ]] || return 1
  jq -e '
    def epoch: type == "number" and . >= 0 and floor == .;
    .schema == "inari.dr-recovery-input/v1"
      and (.pitrTargetEpoch | epoch) and (.recoveredSentinelEpoch | epoch)
      and (.walArchiveEpoch | epoch) and (.sentinelRecovered == true)
      and (.checks | type == "array" and length == 3)
      and ([.checks[].name] | sort == ["pitr", "sentinel", "walArchive"])
      and all(.checks[]; .status == "passed")' "$path" >/dev/null || return 1
  fields="$(jq -r '[.pitrTargetEpoch, .recoveredSentinelEpoch, .walArchiveEpoch] | @tsv' "$path")" || return 1
  IFS=$'\t' read -r target sentinel wal <<< "$fields"
  (( target <= incident && target + 300 >= incident && sentinel <= target && wal >= target )) || return 1
  rpo="$(dr_rpo_seconds "$incident" "$sentinel")" || return 1
  printf '%s %s %s %s\n' "$target" "$sentinel" "$wal" "$rpo"
}

dr_validate_full_verification() { # full-verification.json
  local path="$1"
  [[ -f "$path" ]] || return 1
  jq -e '
    .schema == "inari.dr-full-verification/v1"
      and (.checks | type == "array" and length == 5)
      and ([.checks[].name] | sort == ["agentReconnect", "canonicalSmoke", "openfgaRebuild", "outboxReplay", "permissionMatrix"])
      and all(.checks[]; .status == "passed")' "$path" >/dev/null
}
