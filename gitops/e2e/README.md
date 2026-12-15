# gitops/e2e/ — persistent e2e environment on the platform cluster

GitOps root for the long-lived e2e environment (architecture plan C4;
contract: [docs/e2e/environment-contract.md](../../docs/e2e/environment-contract.md)).
Synced onto the platform cluster by the pointer Application
`apps/7kgroup/inari-e2e-env.yaml` in `7k-app-of-apps` (path `gitops/e2e/env`,
recurse). Everything here deploys into namespace **inari-e2e** under
AppProject **inari-e2e**.

## Topology

| Hostname (grey-cloud: `cloudflare-proxied=false`) | Serves |
|---|---|
| `https://inari-e2e.7kgroup.org` | console (`/`) + inari-server API (`/api/v1`) — single origin, invariant 3 |
| `https://auth-e2e.7kgroup.org` | dedicated e2e Keycloak, realm `inari` (bundled in platform-config) |
| `https://inari-e2e-gw.7kgroup.org` | agent gateway (ConnectRPC, whole-host routing) |
| `git://git-service.inari-e2e.svc:9418` | in-cluster git service → `E2E_GIT_URL` |

| App (wave) | Contents |
|---|---|
| `inari-e2e-env-extras` (-1) | namespace + ESO secrets (`env-extras/`) |
| `inari-e2e-platform-config` (0) | CNPG Cluster, Keycloak CR + realm import (chart `charts/inari-platform`) |
| `inari-e2e-nats`, `inari-e2e-openfga`, `inari-e2e-git-service` (1) | dependencies |
| `inari-e2e-server`, `inari-e2e-console` (3) | first-party components |

The file values are the **non-HA app steady state** (1 server replica,
memory cache, no kubeproxy). NATS stays 3-node with R=3 streams in every
mode. Candidate image tags and HA app values are applied per run by the W3
env-prep step; the release gate tests exactly the run's artifact set, never
"whatever is deployed" (invariant 5). CNPG is
**three instances** since W9 (`env/platform-config.yaml`) to make the chaos
primary-failover experiment valid; wait for all three replicas/backfill to be
healthy before running it. This is an e2e-only topology change, not a chart
default or live-instance change.

## Image and artifact pull path — upstream GHCR

All first-party images and OCI artifacts come directly from their existing
upstream `ghcr.io/7k-inari/*` repositories. Candidate resolution supplies the
exact stable source commit, tag, and immutable digest for every component;
env-prep and agent installation preserve those identities, including both
platform children. The k6 runner likewise uses its exact upstream GHCR
`tag@digest`. No proxy-cache repository or scan credential is required.

Cosign remains mandatory for server, kubeproxy, runtime OpenAPI, independent
contract OpenAPI, agent, and UI bundle using their exact digests. The release
process no longer performs image vulnerability scanning: **no
vulnerability-scan coverage remains in this workflow**, and no scan JUnit or
report is emitted. Historical evidence remains retained and is not rewritten.

## Git service (replaces the kind hostPath coupling)

inari-server runs with `INARI_GIT_PROVIDER=local`,
`INARI_GIT_LOCAL_ROOT=/var/lib/inari/git`, writing real bare repos (go-git)
into the RWX PVC `inari-e2e-git`. The `git-service` Deployment mounts the
same PVC and serves it with `git daemon --export-all` (ClusterIP :9418,
unauthenticated, e2e-internal). Suites clone via `E2E_GIT_URL` instead of
reading a host filesystem. Dumb HTTP cannot serve these repos (no
`update-server-info` ever runs); the git protocol is the minimal correct
choice.

## Prerequisites (one-time user actions BEFORE the env is synced)

1. **Vault KV `inari-e2e/database`** — properties: `superuser-password`,
   `inari-password`, `keycloak-password`, `openfga-password` (random).
   Connection URIs are templated in the ExternalSecret; Vault holds
   passwords only.
2. **Vault KV `inari-e2e/personas`** — properties: `dev-admin`, `operator`,
   `editor`, `viewer`, `member`, `ops` (consumed by the W3 seed step and
   suites; the ExternalSecret maps them onto `-password`-suffixed target
   keys). `ops` is the janitor's e2e-ops approver identity (E2E_OPS_PASSWORD);
   the remoteRef is non-optional, so a missing property fails the WHOLE
   personas secret.
3. **Vault Kubernetes-auth role `inari-e2e-server`** — bound to SA
   `inari-server` in namespace `inari-e2e`; policy: `update` on
   `secret/data/inari/clusters/*` (cluster-registration exchange).
   Caveat: the server hardcodes the `inari/clusters/` prefix, shared with
   the live instance — isolation rests on UUID cluster IDs (accepted,
   architecture plan risk R2 equivalent).
4. **GitHub credentials** — use the existing GitHub App installation scoped to
   this repository with metadata read, contents read/write, pull-requests
   read/write, and issues read/write. Configure Actions variable
   `RELEASE_PLEASE_APP_ID` and secret `RELEASE_PLEASE_APP_PRIVATE_KEY`; the
   release workflows create same-job, repository-scoped installation tokens so
   Release PR updates trigger checks without an Actions-token fallback. Also
   configure `ARGO_TOKEN` as the full Bearer header for the namespace-scoped
   `e2e-submitter` identity. No external evidence service credentials are
   required.
5. **HA template fixture** — the public, immutable GHCR packages
   `e2e-templates/go-service` and `e2e-templates/index` back the real HA
   scaffold-recovery probe. They are unsigned development-only fixtures, not
   production catalog content. Refresh them through `e2e-template-fixture.yml`
   and pin the new index digest as described in `scripts/e2e/template-fixture/README.md`.
6. **CNPG backup Garage + Vault (manual reset proof only)** — create a dedicated
   Garage bucket and a key with read/write on only that bucket (`owner=false`),
   then `vault kv put secret/inari-e2e/cnpg-backup access-key-id='<id>'
   secret-access-key='<secret>'`. Do not reuse `argo-workflows-s3-credentials`.
   `env-extras/cnpg-backup*.yaml` projects only this dedicated credential. Both
   the reset CronWorkflow and ScheduledBackup remain suspended until the later
   reviewed manual proof; implementation alone is not backup/restore evidence.

DNS needs no action: external-dns creates the records from the HTTPRoute
annotations (same mechanism as the live instance, proxied flag flipped).

### Deliberate exception to "secrets via ESO"

`keycloak.adminClient.secret` in `env/platform-config.yaml` is a committed
random 48-hex value, not Vault-synced: the chart renders it into BOTH the
realm import and the `inari-keycloak-admin` secret, so it must exist at
helm-render time. Blast radius is realm-admin on the throwaway e2e realm
only. A chart knob (`adminClient.existingSecret`) would not fix the
realm-import-time registration; documented as accepted.

## e2e-handoff ConfigMap convention

The W3 seed step resolves the discovered values (Keycloak user id, org ids,
cluster id — the kind-era `Handoff` struct fields) once after every
env-prep and publishes them as ConfigMap **`e2e-handoff`** in namespace
`inari-e2e` (keys: `namespace`, `tenant`, `kc_uid`, `org_kc_id`,
`cluster_id`, `org_id`, `agent_namespace` — the agent chart's namespace,
from `E2E_AGENT_NAMESPACE`, so suites never hardcode `inari-system` —
`toolbox` — the curl-transport pod the Go suite
execs into, see `env-extras/toolbox.yaml`; the kind-era
`git_host_dir`/`agent_chart_dir` are gone — replaced by `E2E_GIT_URL` / the
env's fixed charts). Suites read the ConfigMap instead of a handoff JSON
file; `E2E_SEEDED=true` gates every suite leg (contract §1.1).

## Verification (P0 exit criteria)

1. All seven apps Synced + Healthy (incl. the chart's PostSync
   realm-verify job) — `argocd app list -p inari-e2e`.
2. `curl https://inari-e2e.7kgroup.org/config.js` → 200;
   `curl -o /dev/null -w '%{http_code}' https://inari-e2e.7kgroup.org/api/v1/tenants`
   → 401. (No public health endpoint is routed: inari-server's `/healthz`
   is server-root only while the HTTPRoute matches prefix `/api`, so a 401
   from a real API operation is what proves route + server + auth
   middleware.)
3. `curl https://auth-e2e.7kgroup.org/realms/inari/.well-known/openid-configuration`
   → 200 with `issuer` == `https://auth-e2e.7kgroup.org/realms/inari`,
   from a runner pod (W3) or any in-namespace pod.
4. Pods run the selected upstream GHCR `tag@digest` images, and live image IDs
   match the candidate's locked digests.
5. `dig +short inari-e2e.7kgroup.org` returns the origin IP, not
   Cloudflare (grey-cloud confirmed).
6. `git ls-remote git://git-service.inari-e2e.svc:9418/` reachable from a
   pod in the namespace.

## Argo Workflows plane (`argo-workflows/` + `chainsaw-hooks/`)

Synced by the **second pointer app** (`apps/7kgroup/inari-e2e-workflows.yaml`
in 7k-app-of-apps, path `gitops/e2e/argo-workflows`, destination
`inari-e2e`). Test DEFINITIONS only — the Argo Workflows install itself
lives in 7k-app-of-apps (W1).

| File | Contents |
|---|---|
| `workflowtemplate-e2e-stack.yaml` | The one parameter-driven workflow: validate immutable candidate → direct-GHCR digest cosign → optional explicit previous-stable upgrade → digest-pinned env-prep → seed → agent-ensure → Ginkgo/Playwright/API-schema/fuzz/k6/chaos legs. onExit archives candidate JSON, run-outcome JUnit, suite JUnit, and manifest to S3 |
| `.github/workflows/e2e-candidate.yaml` | Shared GitHub resolver/submitter used by Release PR, nightly, weekly, dispatch-only upgrade, and dedicated manual callers; Argo executes the exact supplied candidate |
| `.github/workflows/e2e-manual.yaml` | Dispatch-only immutable base or temporary-component debug candidate. Trusted-main resolver, exact tag/digest/source-revision binding, mandatory cosign, full-ref execution, debug artifacts; smoke/nightly only and never release/M0/scheduled credit |
| `workflowtemplate-e2e-janitor.yaml` + `cronworkflow-janitor.yaml` | Reap `e2e-*` orgs older than retention-days (contract invariant 6), skipping `e2e-org` + active runs; every 6h. Two identities: requests as dev-admin, approves as **e2e-ops** (lifecycle approvals are never self-decidable) |
| `.github/workflows/e2e-nightly.yaml` | 03:17 UTC full surface incl. quarantined, RC bundle charts with signed stable components, env-wide HA flip, and digest-pinned tunnel scenario |
| `.github/workflows/e2e-weekly.yaml` | Saturday 02:17 UTC `mode=weekly`, `weekly-suite=load` by default. Chaos activation gates are unchanged; load and chaos never become PR gates |
| `workflowtemplate-e2e-nightly-reset.yaml` + `cronworkflow-nightly-reset.yaml` | Semaphore-coordinated fresh Backup → ArgoCD recovery → direct/DR content → reseed/API/UI smoke with S3 evidence; **both schedules suspended** pending manual and scheduled proofs |
| `reset-rbac.yaml` | Namespaced reset-only identity: exact Cluster/Backup/PVC operations, quiesce policies, read-only platform selfHeal assertion; no Secret or Application mutation |
| `../env-extras/cnpg-backup-credentials.yaml` + `../env-extras/cnpg-backup.yaml` | Dedicated Vault/ESO Garage credential, Barman ObjectStore, and suspended ScheduledBackup |
| `semaphore-e2e-env-lock.yaml` | One permit — serializes every run against the single env |
| `rbac.yaml` | Runner SAs (e2e-runner default; e2e-seed, e2e-agent-ensure, e2e-chainsaw-hook, e2e-load per step; e2e-submitter for the GHA wrappers), the env-prep Application-patch Role in ns argocd, the controller semaphore-write fix, and the e2e agent namespace + cluster RBAC |
| `chaos-rbac.yaml` | W9 separate `e2e-chaos-driver` / `e2e-chaos-runner` SAs, Roles, and RoleBindings in `inari-e2e` only; Litmus CRUD, exact target/workload reads, pod log/exec and recorded-resource cleanup. No Secret, Node, Namespace, CRD, ClusterRole, or live-agent permissions |
| `env-contract-configmap.yaml` | The non-secret half of the env contract, envFrom'd into every leg |
| `artifact-repo-credentials.yaml` | GarageKey + GarageReferenceGrant copying the artifact-repo S3 creds into inari-e2e (artifact secrets resolve in the workflow's namespace) |
| `../chainsaw-hooks/smoke-job.yaml` | PostSync chainsaw smoke Job, attached to the inari-e2e-server app as a second source — every candidate flip is smoke-gated. **Deviation (Q9):** only chainsaw runs as a PostSync hook; the taxonomy §3 Ginkgo/Playwright smoke sets run via `mode=smoke` submissions |

Completed `e2e-stack` workflows and their pods expire after 1 day on success
or 7 days on failure (`spec.ttlStrategy`), preserving failure evidence while
bounding namespace pod growth. JUnit/report artifacts persist independently
in S3.

Env-prep mutates the child Applications (`inari-e2e-server` /
`inari-e2e-console` / `inari-e2e-nats`) by JSON patch —
`targetRevision` + `helm.valuesObject`. **ArgoCD never merges
`helm.values` with `helm.valuesObject`** (`ValuesYAML()` returns one XOR
the other, argo-cd v3.3.8 values.go), so the env files carry their
baselines as `valuesObject` and every env-prep patch writes the COMPLETE
desired object (baseline + per-run flip), never a delta. The env pointer
app carries `ignoreDifferences` for exactly those fields, so the patches
persist for the run's duration and each run re-converges the env to its
own artifact set (hard rule 5). Platform apps are health-checked, never
mutated.

**NATS is permanently 3-node clustered with R=3 streams**: JetStream cannot
convert a standalone-born PVC to clustered in place (no meta leader — the
2026-11-07 nightly died on exactly this), and flipping streams between R=1
and R=3 remaps every consumer (the 2026-11-10/11 nightlies then died on
corrupt consumer Raft state). `env/nats.yaml` and env-prep both pin
`cluster.enabled: true, replicas: 3`; the server env and env-prep pin
`nats.streamReplicas: 3`. The HA flip covers server/console/agent only.

### Manual immutable debug candidates

Use `e2e-manual.yaml` for an exact immutable base or temporary server/agent/
console components. It requires a full bundle commit and uses resolver code from
the trusted manual caller SHA on main, not from the selected older bundle. Each
override group requires full source commits and fixed GHCR `repository:tag@digest`
references. Resolution proves each tag/digest pair, optional source-tag/commit
pair, OCI source revision (or an accepted signed-provenance binding), agent chart
metadata, and console contract relationship before Argo. Missing publisher
provenance fails closed and requires a component-publisher repair; verification
is never disabled.

Debug candidates allow only `smoke` or `nightly`; stable+nightly and smoke with
quarantine are invalid. They retain the base lock and bundle, record a new
candidate ID over the base and every override, and produce
`debug-candidate[-result]-<run>-<attempt>` artifacts marked **NON-RELEASE /
NON-GATING**. Argo independently revalidates manual provenance, all flattened
refs/tags/digests, and mandatory cosign. Agent and tunnel execution consume the
frozen full refs, including v-prefixed temporary tags. Manual success supplies no
release, promotion, M0, scheduled-nightly, load, chaos, or restore credit.

Manual runs use the GitHub callers so they cannot bypass candidate resolution:
`gh workflow run release-e2e.yaml -f channel=rc` for a published matching RC,
or `gh workflow run e2e-nightly.yaml` for full coverage. The submitter token
must be the FULL Authorization header; harvest it with
`printf 'Bearer %s' "$(kubectl -n inari-e2e get secret e2e-submitter-token -o jsonpath='{.data.token}' | base64 -d)"`.
Every run archives candidate JSON, JUnit, native diagnostics, and a run manifest
in the Garage bucket at `e2e/<workflow-uid>/`.

### LitmusChaos legs (`mode=weekly`, W9)

The namespaced operator install is owned by
`7k-app-of-apps/apps/7kgroup/litmuschaos.yaml` (litmus-core 3.31.1,
operator/runner 3.31.0). After that GitOps PR merges, prove the Application
Healthy, deployment `litmus` Ready, all three Litmus CRDs Established on RKE2
1.35, and no chart ClusterRole/ClusterRoleBinding. The bundle owns only test
definitions/RBAC/workflow legs.

`weekly-suite=chaos` skips k6 for focused manual acceptance; `all` requires
k6 success and then runs five serialized scenarios. `chaos-scenario` selects
one or all five; `negative-control` is manual-only and intentionally red.
See [`scripts/e2e/chaos/README.md`](../../scripts/e2e/chaos/README.md) for the
exact scenario contracts, submit command, native score/JUnit semantics, S3
evidence, and break-glass cleanup. Every leg runs under the existing
`e2e-env-lock`, and its JUnit is archived to S3 even when the leg fails.

The scheduled cron remains `weekly-suite=load` until the stability and reset
gates in that runbook are both satisfied. The implemented reset remains
suspended through its manual and scheduled restore proofs and must not be used
to justify recurring chaos from implementation alone.

### Nightly reset ownership and failure contract

The recovery-only platform overlay keeps `automated.selfHeal: true` before,
during, and after reset. Git always renders
`bootstrap.recovery.backup.name=e2e-nightly-reset-current` and no creation-time
plugins. After UID-preconditioned source deletion ArgoCD, not the reset driver,
recreates a new-UID/new-PVC recovery; there is no initdb path. Only `/spec/plugins` uses
the `e2e-nightly-reset` field manager, after direct content proof and with a new
server name. Every ordinary Cluster field remains ArgoCD-owned.

The fixed Backup name is rebound to a newly completed Backup after writers are
quiesced and a unique marker commits. The workflow rechecks that UID before
deletion, proves exact marker/realm/OpenFGA content before reseed, and then
runs ordinary smoke. Static Git deliberately has no `targetImmediate`; normal
WAL replay occurs only while application writers remain quiesced.

Pre-deletion failures release quiesce and preserve the old data. Post-deletion
failures never invoke initdb: ArgoCD continues the same plugin-free recovery
while writers stay quarantined and archiving stays off. Retain the current
Backup and use reviewed verification/resume rather than another ordinary
nightly. Outside reset, ordinary drift self-heals; only reset-owned plugin drift
is deferred. An out-of-band Cluster deletion recovers from the last current
Backup with plugins absent.

This overlay requires the existing healthy source Cluster. **Do not install it
into an empty namespace.** A fresh namespace needs a separate reviewed day-0
initdb/initial-backup revision before adopting recovery-only Git. See
`scripts/e2e/reset/README.md` for the state machine, offline tests, evidence,
and later-only manual submission contract.

### Fuzz leg (`mode=nightly`, W8)

The nightly DAG ends with an official-Schemathesis API-fuzz leg after both
Ginkgo and Playwright finish. Its dependency expression includes
`Succeeded|Failed|Errored` for both suites, so a red suite does not suppress
this independent signal. Fuzz is **never** selected by release, edge, upgrade,
smoke, or weekly modes and never blocks a release.

- **Exact contract:** an ORAS init container pulls
  `ghcr.io/7k-inari/inari-server-openapi@<locked-digest>` and requires
  `dist/openapi.yaml`. Missing artifacts or a digest mismatch fail closed.
- **Contained writes:** the runner ensures `e2e-<uid>-fuzz` once and forces
  every `{org}` path to it. DELETE, membership/team/role/RBAC mutations, and
  the global catalog sync are disabled. `createTenant` itself is excluded to
  avoid artificial duplicate-create 500s (inari-server #216). The janitor and
  nightly reset bound residue.
- **Actionable checks:** unexpected 5xx (excluding deliberate feature-disabled
  501 responses) and response-schema violations fail. Undocumented 4xx is
  initially accepted because Huma does not declare every deliberate
  rejection. One worker, 10 req/s, 25 examples/operation/round, 25 failures max,
  and a 20-minute engine budget fit inside the leg's 40-minute deadline.
- **Results:** JUnit lands at `e2e/<uid>/fuzz/junit.xml`.
  The VCR cassette, JSON verdict, exact schema/config, and `st replay` crash
  files live under `e2e/<uid>/fuzz/report/`; see `scripts/e2e/fuzz/README.md`
  for replay and safety details.

A manual acceptance run submits the whole nightly workflow (there is no
fuzz-only bypass around the functional suites):

```
gh workflow run e2e-nightly.yaml --repo 7K-Inari/inari-release-bundle
```

### Upgrade leg (`mode=upgrade`, W5)

The upgrade leg catches migration breakage on data written by a previous
stable release. It is **dispatch-only and non-gating** until its activation
criteria are reviewed. Every run has two independent, explicit inputs:

- the selected immutable **RC candidate** from the reviewed lock; and
- a **previous-stable baseline** (`previous-server-ref`,
  `previous-console-ref`, `previous-server-image`, `previous-console-image`,
  `previous-server-image-digest`, `previous-console-image-digest`). The shared
  resolver requires strict `sha256:<64-hex>` digests and verifies that both
  explicit GHCR tags still resolve to those exact digests before candidate
  resolution or Argo submission. A missing, malformed, or moved-tag mismatch
  fails closed; the baseline never deploys from a tag alone.

The baseline never falls back to the candidate and the candidate never falls
back to stable. Start a run with:

```
gh workflow run e2e-upgrade.yaml --repo 7K-Inari/inari-release-bundle \
  -f previous-server-ref=inari-server-vX.Y.Z \
  -f previous-console-ref=inari-console-vX.Y.Z \
  -f previous-server-image=X.Y.Z \
  -f previous-server-image-digest=sha256:SERVER_IMAGE_DIGEST \
  -f previous-console-image=X.Y.Z \
  -f previous-console-image-digest=sha256:CONSOLE_IMAGE_DIGEST
```

The DAG deploys the baseline, writes an `e2e-<uid>-upgrade` fixture, converges
to the RC candidate, re-runs the gate selection, and asserts fixture survival.
Its synthetic `upgrade` JUnit and all other evidence remain at
`e2e/<uid>/upgrade/` and the other suite prefixes.

Goose migrations run transactionally. An old binary treats a newer database as
a no-op, while a failed migration rolls back instead of poisoning the shared
environment. Drills must use different previous/candidate images so the
rollout actually re-executes migrations. A deliberate sabotage is expected to
fail the run and leave a run-outcome JUnit; remove the sabotage and rerun a
fresh candidate to recover. Never reuse the negative control as a green check.

## Ownership / boundaries

- `gitops/e2e/env/`, `env-extras/`, `git-service/` — the env task (W2).
- `gitops/e2e/argo-workflows/`, `chainsaw-hooks/` — the workflows task (W3b),
  synced by its own pointer (destination `inari-e2e`).
- CNPG barman backup wiring lives in `env-extras/`; reset orchestration/RBAC
  lives in `argo-workflows/`; both schedules remain suspended through proof.

