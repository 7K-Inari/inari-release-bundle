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

## Image pull path — Harbor `ghcr-proxy`

All `ghcr.io/7k-inari/*` images are pulled through the public Harbor
proxy-cache project **`ghcr-proxy`** on `harbor.7kgroup.org` (upstream
`https://ghcr.io`, no upstream credentials — the org's packages are public).
**Hard rule 7: pull-blocking ("prevent pulling vulnerable images") stays
OFF on this project** — e2e deliberately deploys unscanned edge/old images
for upgrade tests; enforcement lives in the workflow scan gate (W6), never
in the pull path.

## Harbor scan gate (W6)

Release-mode runs (`mode=release`) scan exactly the candidate image set
(hard rule 5) with Trivy via the Harbor API before any deploy: the
`harbor-scan-gate` DAG leg runs parallel with `cosign-verify` and blocks
`env-prep`. All Harbor traffic stays on **in-cluster service DNS**
(`harbor-core.harbor.svc.cluster.local` — API, `/v2/` proxy, and
`/service/token`; live-verified 2026-11-07) — the release gate never depends
on the public gateway/DNS/TLS path. Per image (`inari-server`,
`inari-ui-bundle`, `inari-agent` in `ghcr-proxy`) the driver
([`scripts/e2e/scan/`](../../scripts/e2e/scan/)):

1. **Resolves the tag through the proxy cache to its scannable digests** —
   multi-arch indexes are scanned **per platform sub-manifest** (attestations
   skipped): Harbor registers pushed sub-manifests promptly, while index/tag
   registration is async and racy (up to ~7 min wait on children; verified
   against Harbor v2.15.4 source + live). The index's CVE content is the
   union of its platform manifests — same signal, deterministic timing.
2. **Registers + scans each digest**: pull the sub-manifest through the
   proxy, kick blob caching (1-byte range GETs), poll artifact registration,
   then explicit `POST .../artifacts/<digest>/scan` and poll
   `?with_scan_overview=true` until `scan_status=Success` — asynchronous; a
   prior scan is never trusted (scan-on-push latency races).
   `Error`/`Stopped` gets exactly one retrigger.
3. **Archives the full reports** (`additions/vulnerabilities`, per platform)
   in the Garage bucket at `e2e/<workflow-uid>/scan/reports/`.
4. **Fails the run** when the aggregate Critical count exceeds the workflow
   parameter `scan-critical-threshold` (default `0`; `-1` force-fails every
   image — the live self-check of the `>threshold` verdict path), and always
   writes the synthetic **`security` JUnit** (`e2e/<uid>/scan/junit.xml` →
   the run's S3 evidence, including on failure — hard rule 8/10).

Scan API errors fail the gate, including HTTP 400 scanner refusals. The
console bundle is scanned like the other candidate images; there is no
per-artifact exemption for scanner refusals.

Policies that live in **Harbor, never in scripts**: CVE allowlists (project
`ghcr-proxy` → CVE Allowlist), scan-on-push, the daily re-scan schedule. The
gate reads Harbor's own severity summary, so Harbor-side allowlisting is the
single exemption knob. Complements cosign (provenance), never replaces it.

### Prerequisites (one-time owner actions)

1. **Robot account** — Harbor UI → project `ghcr-proxy` → Robot Accounts →
   `e2e-scan-gate`, no expiration, least privilege: **Pull Repository, List
   Repository, Read Repository (Artifact), Create Scan** (the existing Vault
   `harbor/robot` is pull-only and stays untouched).
2. **Vault** — `vault kv put secret/inari-e2e/harbor-robot
   username='robot$ghcr-proxy+e2e-scan-gate' token='<token>'`. Synced by
   `argo-workflows/harbor-scanner-secret.yaml` (ESO, hourly; force via a
   `force-sync` annotation on the ExternalSecret). A missing secret fails the
   release run loud (config-error JUnit) — it never silently skips.
3. **Scan-on-push** — project `ghcr-proxy` → Configuration → enable
   "Automatically scan images on push" (`auto_scan`). Runtime DB config, not
   GitOps-able.
4. **Daily re-scan** — Administration → Interrogation Services →
   Vulnerability → schedule "Scan all" **Daily** (`scan_all_policy`) so
   cached artifacts pick up newly published CVEs between releases.

### Troubleshooting

| Symptom | Likely cause |
|---|---|
| `401`/`403` on the API calls | robot scopes — needs Create Scan + read/pull on `ghcr-proxy`; check Vault entry vs Harbor robot after rotation (ESO refresh/force-sync) |
| `not registered in the ghcr proxy before the deadline` | the proxy never registered the digest — the tag may not exist upstream on `ghcr.io`, or Harbor's background push is wedged (core logs) |
| persistent `scan ended in status "Error"` | Trivy scanner broken — usually vulnerability-DB egress from the cluster |
| release run fails with `scan-gate-configuration` | prerequisite 2 not done / ESO not synced |
| slow first scan of a large image | normal — platforms scan concurrently per image; the leg allows up to 10 min per image (`activeDeadlineSeconds: 2400` overall) |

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
4. **Harbor project `ghcr-proxy`** — public proxy-cache, upstream
   `https://ghcr.io`, no upstream credentials, pull-blocking OFF. Requires
   a Harbor admin credential (Vault `harbor/app`); without the project the
   e2e image values ImagePullBackOff.
5. **Harbor scan-gate robot** (release gate only — runs without it fail loud
   at the scan leg): see §Harbor scan gate → Prerequisites (robot account +
   Vault `inari-e2e/harbor-robot` + scan-on-push + daily re-scan).
6. **GitHub credentials** — use the existing GitHub App installation scoped to
   this repository with metadata read, contents read/write, pull-requests
   read/write, and issues read/write. Configure Actions variable
   `RELEASE_PLEASE_APP_ID` and secret `RELEASE_PLEASE_APP_PRIVATE_KEY`; the
   release workflows create same-job, repository-scoped installation tokens so
   Release PR updates trigger checks without an Actions-token fallback. Also
   configure `ARGO_TOKEN` as the full Bearer header for the namespace-scoped
   `e2e-submitter` identity. No external evidence service credentials are
   required.
7. **HA template fixture** — the public, immutable GHCR packages
   `e2e-templates/go-service` and `e2e-templates/index` back the real HA
   scaffold-recovery probe. They are unsigned development-only fixtures, not
   production catalog content. Refresh them through `e2e-template-fixture.yml`
   and pin the new index digest as described in `scripts/e2e/template-fixture/README.md`.
8. **CNPG backup Garage + Vault (manual reset proof only)** — create a dedicated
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
4. Pods run `harbor.7kgroup.org/ghcr-proxy/…` images; pulling a
   not-yet-cached tag through the proxy returns 200 (pull-through works).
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
| `workflowtemplate-e2e-stack.yaml` | The one parameter-driven workflow: validate immutable candidate → digest cosign + release Harbor scan → optional explicit previous-stable upgrade → digest-pinned env-prep → seed → agent-ensure → Ginkgo/Playwright/API-schema/fuzz/k6/chaos legs. onExit archives candidate JSON, run-outcome JUnit, suite JUnit, and manifest to S3 |
| `.github/workflows/e2e-candidate.yaml` | Shared GitHub resolver/submitter used by Release PR, nightly, weekly, and dispatch-only upgrade callers; Argo executes the exact supplied candidate |
| `harbor-scanner-secret.yaml` | ESO ExternalSecret syncing the Harbor scan-gate robot credentials (Vault `inari-e2e/harbor-robot`); the scan gate fails LOUD until the owner provisions it — a release gate never silently skips (§Harbor scan gate) |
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
  `previous-console-ref`, `previous-server-image`, `previous-console-image`).

The baseline never falls back to the candidate and the candidate never falls
back to stable. Start a run with:

```
gh workflow run e2e-upgrade.yaml --repo 7K-Inari/inari-release-bundle   -f previous-server-ref=inari-server-vX.Y.Z   -f previous-console-ref=inari-console-vX.Y.Z   -f previous-server-image=X.Y.Z   -f previous-console-image=X.Y.Z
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

