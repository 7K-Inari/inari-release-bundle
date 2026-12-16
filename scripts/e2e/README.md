# scripts/e2e — end-to-end suite map

> **Migration contracts:** the target environment contract and label taxonomy
> for the live-env migration are normative in
> [`docs/e2e/environment-contract.md`](../../docs/e2e/environment-contract.md)
> and [`docs/e2e/test-taxonomy.md`](../../docs/e2e/test-taxonomy.md). This
> README documents the current kind-era implementation; the docs above record
> it as the migration baseline.

Canonical home of the Inari e2e suites (relocated from the inari-server
repo's `e2e/` directory). `.github/workflows/release-e2e.yaml` is the CI
gate: a thin wrapper that resolves the candidate artifact set and submits
the Argo WorkflowTemplate `e2e-stack`
(`gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml`) on the
persistent e2e environment — the stack leg (env re-convergence → seed →
suite legs → JUnit/native evidence → S3) lives in the cluster. The kind-era
reusable GHA workflow `.github/workflows/e2e-stack.yaml` is retired.
Only same-repository release-please PRs enter the gate. Fork and non-release
branches skip without secrets; every accepted update resolves a fresh candidate.

Active artifact pulls use exact upstream GHCR tags/digests. Cosign and the other
signature/provenance checks remain mandatory. Harbor-based image vulnerability
scanning is removed from the process, so **no vulnerability-scan coverage remains**
and no scan JUnit or vulnerability report is emitted.

Suites are organized by surface (per the approved e2e
architecture plan §1, "Unified testing folder structure"):

```
scripts/e2e/
├── ui/                       # console UI e2e (Playwright Test suite; see ui/README.md)
│   ├── specs/visual/         # @p2 @visual live-page screenshots + committed baselines (W8)
│   └── specs/a11y/           # @p2 @a11y axe WCAG scans (W8); both nightly-only
├── api/
│   └── api_schema_e2e_test.go    # API ↔ OpenAPI schema conformance (Go, tag e2e)
├── fuzz/                       # Schemathesis config + stdlib token/tenant helpers + stdlib
│                               #   contract tests — the nightly fuzz leg (W8; never in gates)
├── load/                       # k6 load scenarios (flat: common.js + k6-summary.js + 3 scenarios +
│                               #   testrun-template.yaml) — the weekly k6-run legs via k6-operator (W7;
│                               #   NEVER in PR/release gates)
├── chaos/                      # stdlib Go Litmus driver + pinned 3.31.0 fault/engine manifests +
│                               #   opt-in Playwright marker reporter; five sequential weekly scenarios and
│                               #   a manual failing negative control (W9; cron stays load until activation)
├── reset/                      # stdlib Go CNPG reset driver + fake-runner/offline DR tests; fixed-name fresh
│                               #   Backup → ArgoCD recovery → exact content → reseed/smoke (suspended)
├── kubectl/
│   ├── kubectl-access.sh         # control-plane-only kubectl access scenario
│   └── kubectl-tunnel.sh         # gateway-mode chain: kubeproxy → tunnel-agent → apiserver
├── lib/
│   └── ui-proxy.mjs              # single-origin shim shared by the UI suites
├── template-fixture/             # immutable development-only OCI go-service fixture publisher
└── stack/                      # golden-path suite — provisions AND asserts (self-contained Go
    │                           #   module, tag e2e; shell→Go migration complete, golden-path.sh
    │                           #   deleted in phase 3)
    ├── ginkgo_test.go            # TestGoldenPath: Ginkgo bootstrap (RunSpecs + BeforeSuite Load —
    │                           #   in-process bring-up or handoff attach); per-phase assertion specs
    │                           #   live in tenant/cluster/rbac/policy/disruption _test.go, labeled
    │                           #   with the canonical taxonomy (suite/labels.go)
    ├── renderpath_test.go        # M5W2+M5W3-2 render-path validation incl. the provider-keycloak
    │                           #   phases (Label "renderpath", manual-only)
    ├── provision_test.go         # TestProvisionStack/TestProvisionAgent (tag e2eprovision —
    │                           #   targeted chart-install reruns, excluded from the plain e2e run)
    ├── suite/                    # provide.go (kind/hostPath/operators) + provision.go (helm layers)
    │                           #   + seed.go (KC seeding, tenant/cluster/agent) + tenant / cluster /
    │                           #   RBAC / policy / disruption (E2E_HA=1) assertion phases
    ├── internal/                 # thin wrappers: poll, kube, kind, kc, inariapi, fga, helm (CLI exec only)
    └── testdata/                 # e2e values: nats-values.yaml (HA 3-node), nats-values-e2e.yaml
                                #   (non-HA single node), platform/server-values-e2e[-ha].yaml trims
```

## Suite map

| Suite | Path | Runner | CI trigger | Gating |
|---|---|---|---|---|
| Golden path (fast leg) | `stack/` (Go/Ginkgo suite, `E2E_HA=0`) | `go test -tags=e2e -count=1 -timeout 40m -json ./... -args "--ginkgo.label-filter=(p0\|\|smoke)&&!quarantine" --ginkgo.junit-report=junit.xml` from `scripts/e2e/stack/` (nested module — won't resolve from the repo root). Locally the suite provisions the whole kind stack in-process, then asserts; on the e2e env it attaches to the seed's `e2e-handoff` ConfigMap (`E2E_HANDOFF_CONFIGMAP`) instead. Quarantined Go specs (`Label("quarantine")`) are excluded by the label filter. | release gate: `release-e2e.yaml` submits the Argo WorkflowTemplate `e2e-stack` (`mode=release`, gate label selection) on the persistent e2e environment | **Yes** — `release-e2e.yaml` waits on the Argo run |
| Golden path (HA leg) | `stack/` (Go/Ginkgo suite, `E2E_HA=1` flips helm replica values + unlocks disruption specs) | same, with `E2E_HA=1` + `E2E_MIGRATIONS_DIR` (`SERVER_MIGRATIONS_DIR` kept as a legacy alias) | the GitHub-scheduled nightly Argo run executes HA; the release gate submits `ha=true`; otherwise manual `argo submit -p ha=true` | Yes on release runs (gate), non-blocking in the nightly |
| Render-path validation (M5W2 + M5W3-2 keycloak, operator sunset) | `stack/renderpath_test.go` + `stack/suite/renderpath.go` (Ginkgo Ordered specs, `Label("renderpath")` — no priority label, so the gate/nightly filters never select them) | handoff-attached to a provisioned stack: provision with `KEEP_CLUSTER=true E2E_PROVISION_ONLY=1 E2E_HANDOFF_PATH=… go test -tags=e2e ./...` from `scripts/e2e/stack/`, then `E2E_HANDOFF_PATH=… go test -tags=e2e . -args --ginkgo.label-filter=renderpath` | none — manual validation suite | No — manual only |
| API schema conformance | `api/api_schema_e2e_test.go` | `go test -tags=e2e` inside the inari-server checkout at the locked full commit | Argo WorkflowTemplate `apischema` task (`mode=release` only, after the seed) | Yes — release gate only |
| API fuzz (W8) | `fuzz/` (`schemathesis.toml`, Python stdlib runner/token/tenant helpers, contract tests) + the `fuzz` leg in the e2e-stack WorkflowTemplate | `st run` against the OpenAPI OCI tag matching `server-image`; tests: `python3 -m unittest discover -s scripts/e2e/fuzz -p 'test_*.py'` | `mode=nightly` only, serialized after both Ginkgo and Playwright outcomes; emits `fuzz` JUnit + VCR/JSON/crash reports to S3 | **No — never in PR or release gates**; unexpected 5xx (except deliberate 501) and schema violations fail the nightly leg |
| Console UI e2e | `ui/` (Playwright Test) + `lib/ui-proxy.mjs` + `ui/seed/seed-personas.mjs` | `npx playwright test --config playwright.config.ci.ts --grep @p0 --grep-invert @quarantine` in `ui/` | Argo WorkflowTemplate `playwright` tasks (2 shards, every mode except `weekly`) | Yes on release runs (gate), non-blocking otherwise |
| Golden path (nightly, incl. quarantined Go specs) | `stack/` (Go/Ginkgo suite) | same as the fast leg, but the label filter is `p0\|\|p1\|\|p2` so `Label("quarantine")` specs run | GitHub `.github/workflows/e2e-nightly.yaml` (03:17 UTC or dispatch) → shared resolver → Argo `mode=nightly` | No — nightly only, non-blocking |
| Console UI e2e (full, incl. quarantine) | `ui/` (Playwright Test) | `npx playwright test --config playwright.config.ci.ts --grep "@p0\|@p1\|@p2"` (includes `@quarantine`, `continue-on-error`) | the same GitHub-scheduled nightly Argo run — single env re-convergence, playwright legs run the full tag set | No — nightly only, non-blocking |
| Manual immutable debug stack | Existing smoke/nightly suites with an exact immutable base and optional complete server/agent/console debug groups | Trusted-main `rc-candidate.sh resolve-manual` → shared candidate workflow → Argo; exact source/tag/digest/revision proof and mandatory cosign | `.github/workflows/e2e-manual.yaml` dispatch only; `e2e-manual` concurrency plus the shared Argo semaphore | **No — NON-RELEASE / NON-GATING**; no scheduled-nightly, promotion, M0, load, chaos, or restore credit |
| Console visual + accessibility (W8) | `ui/specs/visual/` (+ committed container-locked snapshots) and `ui/specs/a11y/` | targeted: `npx playwright test --grep "@visual\|@a11y"` in `ui/`; normal runs use the existing priority filters | the existing two `playwright` shards select both `@p2` layers in `mode=nightly`; no new workflow leg | No — `@p2` keeps both layers out of release, upgrade, and smoke gates |
| Upgrade path (previous stable → candidate) | reuses `stack/` + `ui/` gate selections on the upgraded env; the leg itself lives in `gitops/e2e/argo-workflows/workflowtemplate-e2e-stack.yaml` (`mode=upgrade`: resolve-previous → env-prep-previous → fixture → candidate env-prep → suites → upgrade-assert) | Argo workflow on the live env; Ginkgo `(p0\|\|smoke)&&!quarantine` + Playwright `--grep "@p0\|@smoke" --grep-invert @quarantine` + fixture-survival JUnit | `.github/workflows/e2e-upgrade.yaml` (dispatch-only with an explicit previous-stable baseline); drill runbook in `gitops/e2e/README.md` | No — non-gating; release-gating flip is a follow-up after ~2 weeks stable |
| Load suite (W7) | `load/` (k6 scenarios: permissions-cache, login-storm, provisioning-outbox — flat layout, vendored k6-summary; see `load/README.md`) + the `k6-run` legs in the e2e-stack WorkflowTemplate (`mode=weekly`) | k6-operator TestRuns on the e2e env (direct `ghcr.io/grafana/k6-operator:runner-v1.7.0@sha256:438608609908bd244420f634634e771e6c180c9c34c3d45e4ae665294889008e` runner); locally any `k6 run` with the contract env vars | `.github/workflows/e2e-weekly.yaml` — Saturday 02:17 UTC or dispatch, resolving the selected RC before Argo submission | **No — never in PR or release gates** (hard rule 6); threshold breaches fail the weekly run (k6 nonzero exit) and are archived in S3 |
| Chaos resilience (W9) | `chaos/` (stdlib Go driver, pinned Litmus 3.31.0 experiments/engines, Playwright marker reporter) + five sequential `chaos-run` legs and `chaos-rbac.yaml` | `go test ./...` and `node --test reporter.test.mjs` in `chaos/`; live: `argo submit --from workflowtemplate/e2e-stack -n inari-e2e -p mode=weekly -p weekly-suite=chaos -p chaos-scenario=<scenario> -p ha=true ...` (see `chaos/README.md`) | manual chaos-only acceptance now; scheduled `weekly-suite=all` only after three green scheduled nightlies + latest scheduled k6 and an enabled restore-tested reset. Cron remains `load` until then | **No — never in PR or release gates**; each leg emits `chaos.<scenario>` JUnit/native score + S3 evidence. Manual negative-control intentionally fails then recovers |
| Nightly CNPG reset / DR | `reset/` (stdlib Go driver) + `chainsaw/dr/restored-content` + `workflowtemplate-e2e-nightly-reset.yaml` | `go test ./...`, `go test -race ./...`, `go vet ./...` in `reset/`; offline Argo/actionlint/YAML checks | Later reviewed manual submission with an exact source SHA after owner Garage/Vault setup; CronWorkflow and ScheduledBackup remain suspended until proof | **No live or scheduled evidence in this child**; exact Backup/restore/marker/timing/cleanup/semaphore evidence is required for later acceptance |
| kubectl access | `kubectl/kubectl-access.sh` | bash script (docker etcd + kube-apiserver; no kind) | not wired into CI yet | No — manual scenario |
| kubectl tunnel (gateway) | `kubectl/kubectl-tunnel.sh` | bash script (docker etcd + kube-apiserver + Keycloak + postgres + OpenFGA + kubeproxy + tunnel-agent; no kind). Pulls both components from exact tag@digest inputs; local source builds require `ALLOW_SOURCE_BUILD=1`; asserts impersonation, 503 upgrade path, 410 kill-switch, per-cluster client revoke, max-lifetime reaper | the shared candidate workflow's `kubectl-tunnel` job (both stable component images by digest, source checkouts at full locked commits) | No — nightly only, non-blocking |

## Workflow call graph

```
release-e2e.yaml       (same-repo release-please PR opened/synchronize:
                        classify stable|RC → e2e-candidate.yaml)
e2e-nightly.yaml      (03:17 UTC, non-blocking, full RC surface + tunnel)
e2e-weekly.yaml       (Saturday 02:17 UTC, non-blocking RC load/optional chaos)
e2e-upgrade.yaml      (dispatch-only RC candidate + explicit stable baseline)
e2e-manual.yaml       (dispatch-only exact base + optional immutable debug overrides)
        │
        └─ e2e-candidate.yaml: resolve once → candidate.json + summary →
           source-SHA integration/tunnel → Argo submit/wait → PR result

edge.yml              (unchanged per-main chart publication; never an E2E input)

Argo (cluster, ns inari-e2e)
└── WorkflowTemplate e2e-stack: validate candidate → verify signatures →
    converge exact chart commit + image/chart digests → seed → suites →
    candidate.json + JUnit + native diagnostics + manifest in S3
```

A Release PR update cancels its older GitHub run and stops older same-PR Argo
submissions. Scheduled runs select only the highest published bundle RC that
matches the reviewed stable-component lock; before one exists they fail red and
non-blocking rather than selecting a stable bundle. Reruns reuse and revalidate
the first attempt's recorded bundle tag. Manual debug runs instead require an
explicit bundle commit and use trusted resolver code from the manual caller SHA
on main. Their overridden component tags are frozen by digest before Argo and
are never re-resolved during env-prep, agent installation, or tunnel execution.

Artifacts live in the Garage S3 bucket (`argo-workflows-artifacts`,
`e2e/<workflow-uid>/...`) with bucket-lifecycle retention. Candidate JSON is
also uploaded as a GitHub Actions artifact and shown in the PR/check summary.
The `argo-diagnostics-<run-id>-<attempt>` GitHub artifact additionally contains
a reduced structured JSON with only failed/onExit node identity and phase plus
the explicit `diagnostics-summary` output parameter. OnExit derives that
parameter from collected JUnit and the known run outcome using bounded XML
parsing, including failed/error test identities, sanitized bounded messages,
suite counts, and truncation metadata. GitHub reads it from the onExit node's
`outputs.parameters` (or an explicitly exported workflow-level `status.outputs`
representation, never assumed); duplicate representations must be identical or
the summary is rejected. A `generationError` fallback contains only bounded
generator exit code, availability/writability flags, and a generic error class,
with `failedSpecEvidence: false`; it is never failed-spec evidence. The full raw
workflow, arbitrary parameters, and argo cp/native-log success are neither
uploaded nor required.
Diagnostics upload precedes the candidate gate where practical, but **Argo's
graph alone determines the gate**. Diagnostics collection, copy, sanitization,
or upload failures emit visible warnings/degraded status without turning an
otherwise successful Argo run red, and never suppress an Argo failure. The
sanitizer runs from the exact `github.sha` `control-diagnostics` checkout,
independently of the selected bundle ref. Sanitization before any upload remains
mandatory: raw logs and rejected files are never uploaded, while other sanitized
partial evidence remains available. Only numeric outcomes, counts, and report
paths are printed to logs and the PR result. Pattern-based redaction cannot
prove that every secret is detected, so review artifacts before sharing.

## Flakiness containment

The gate NEVER runs a quarantined test — the direct analog of inari-server's
`flaky` build-tag convention.

- **Gate command:** Playwright uses `--grep @p0 --grep-invert @quarantine`;
  Ginkgo uses `(p0||smoke)&&!quarantine`.
- **Nightly:** both runners include their full `p0||p1||p2` selection,
  including quarantine, against the selected RC.
- **File/triage:** a maintainer opens or dedupes an `e2e-flake` issue with the
  test identity and Argo/S3 evidence links. There is no automatic external
  flake-analytics feed.
- **Quarantine:** tag Playwright `@quarantine` or Ginkgo
  `Label("quarantine")`, with the issue/reason in a comment. Remove the label
  and close the issue after about two stable nightly weeks.
- **Automation:** `ui/quarantine-issues.mjs` handles only GitHub-only expiry
  (14-day warning, 30-day `quarantine-overdue`) and the pinned
  `[quarantine-budget]` issue (default budget 10). `DRY_RUN=1` plans without
  mutating GitHub.

## Running locally

### Golden path (kind full stack)

Prereqs: `docker`, `kind`, `kubectl`, `helm`, `jq`, `git`, Go, plus a checkout
of the `inari-agent` repo next to this one (or set
`AGENT_CHART_DIR` explicitly). Build the e2e images
first (`inari/server:e2e` from inari-server, `inari/agent:e2e` from
inari-agent). For the HA assertions also set `E2E_MIGRATIONS_DIR` to the
inari-server checkout's `internal/db/migrations`.

One command (shell→Go migration phase 3 — `golden-path.sh` is deleted):
the Go/Ginkgo stack suite provisions the whole stack in-process (kind
cluster + git hostPath → operators → helm charts in dependency layers → KC
seeding → tenant/cluster/agent) and then asserts:

```sh
cd scripts/e2e/stack
KEEP_CLUSTER=true E2E_HANDOFF_PATH=/tmp/inari-e2e-handoff.json \
  go test -tags=e2e -count=1 -timeout 40m ./...    # add E2E_HA=1 + E2E_MIGRATIONS_DIR for the HA leg
```

`KEEP_CLUSTER=true` keeps the kind cluster and the git host dir alive after
the run (for the api-schema/UI suites or inspection); without it the suite
tears both down at test end. Pointing `E2E_HANDOFF_PATH` at an EXISTING
handoff file skips provisioning entirely and asserts against that
already-running stack (fast local reruns). `-timeout` must exceed go
test's 10m default — bring-up + assertions take longer.

The suite is Ginkgo v2: specs carry the canonical labels
(`stack/suite/labels.go` — one priority label `p0|p1|p2` each, plus `smoke`/
surface labels and `quarantine`; the `renderpath` manual-validation specs
are the deliberate no-priority-label exception, selected only via
`--ginkgo.label-filter=renderpath`). Select subsets with
`-args --ginkgo.label-filter=...` (e.g. `"(p0||smoke)&&!quarantine"` for the
release gate, `p0||p1||p2` for the nightly incl. quarantine) and emit JUnit
with `--ginkgo.junit-report=junit.xml`. On the live e2e environment the
suite attaches via `E2E_HANDOFF_CONFIGMAP=<namespace>/e2e-handoff` (the
ConfigMap the seed step writes) instead of provisioning kind.

Env knobs: the full kind-era variable reference (defaults, semantics, and
the old→new mapping) is maintained as the migration baseline in
[`docs/e2e/environment-contract.md` §2.1](../../docs/e2e/environment-contract.md)
— this README intentionally does not duplicate it.

## CI caching (retired — kind-era GHA only)

The reusable GHA workflow `e2e-stack.yaml` that owned these caches is
**retired** (the stack leg moved to the Argo WorkflowTemplate on the
persistent e2e environment, which pulls exact upstream GHCR artifacts directly —
no image tars, no GHA cache keys). The notes below are kept as historical
reference for the local kind loop; `stack/testdata/images.txt` still pins
the images/versions the local suite uses.

| Cache | Key | Invalidates when |
| --- | --- | --- |
| Image tar (`/tmp/e2e-images/images.tar`) | `e2e-images-{os}-{hash(images.txt)}` (no restore-keys) | any pin in `images.txt` changes |
| Helm repo config + index (`~/.config/helm` + `~/.cache/helm`) | `helm-{os}-{hash(images.txt)}` (+ soft `helm-{os}-` restore-key) | chart pin bump (manifest records pins) |
| Go modules | setup-go hash of `stack/go.sum` (`cache-dependency-path`) | stack dep bump |
| Playwright browsers | `playwright-{os}-{ImageVersion}-{hash(ui package-lock.json)}` | ui lockfile or GH runner image bump |
| Buildx layers (inari-agent, repair-path inari-server) | GHA cache scopes `inari-agent` / `inari-server` | automatic per-layer |

**Image preload mechanism**: a single `docker save` tar of every image in
`stack/testdata/images.txt` (kind node image, CNPG operator + postgres
operand, keycloak + operator, NATS trio, OpenFGA, Vault, ESO, HA redis,
console nginx/oras, curl). On a cache hit the workflow `docker load`s the
tar (for the `kindest/node` image), pre-creates the cluster with
`kind create`, and runs one `kind load image-archive` (targets all nodes —
HA-leg safe); the Go suite then ADOPTS that cluster (`E2E_ADOPT_CLUSTER=1`,
`GIT_HOST_DIR=/tmp/inari-e2e-git`) instead of recreating an empty one. On a
miss all images are pulled in parallel (`xargs -P8`) and saved to the tar.
Chosen over a runner-local registry + containerd mirror: fewer moving
parts, no mirror plumbing in the suite's kind config, and identical
behavior on the HA leg. Chart installs force
`imagePullPolicy: IfNotPresent` via e2e-only values/`--set` overrides
(never production defaults) so preloaded images are used as-is, and the
rendered image refs must match the cached names EXACTLY — containerd
image identity is the full ref string, so the HA redis set pins
`redis.image.registry=docker.io` (the bitnami subchart's default
`registry-1.docker.io` would silently miss the preload and re-pull).
The kind node image is passed to `kind create` tag-only: `docker load`
does not restore RepoDigests, so a `repo:tag@digest` inspect fails on
the loaded image and kind would re-fetch the manifest from Docker Hub
on every hit. On a helm cache hit the workflow sets
`HELM_REPOS_SEEDED=1` and repo add/update are skipped — otherwise they
re-fetch every index each run and the helm cache saves nothing.

**Excluded from the tar** (would break cache correctness): the per-release
`ghcr.io/7k-inari/inari-server:<tag>` (changes every run — pulled +
cosign-verified per job) and `inari/agent:e2e` (built in-job — the buildx GHA
cache covers it).

**Regenerating the manifest**: bump the pin (chart `--version` in
`stack/suite/provision.go`, `defaultKindNodeImage` in
`stack/suite/provide.go`, `CNPG_VERSION`/`KC_VERSION` in
`scripts/install-operators.sh`, or a chart values image), update the
matching pin at the top of `stack/testdata/gen-images.sh`, then run
`stack/testdata/gen-images.sh > stack/testdata/images.txt` and review the
diff. The new file hash becomes the new cache key — no manual cache
busting needed.

### API schema conformance

Requires a running golden-path stack (keep it up with `KEEP_CLUSTER=true`)
and an inari-server checkout. The driver imports inari-server modules and
reads `dist/openapi.yaml`, so copy it into the checkout and run it there:

```sh
cp scripts/e2e/api/api_schema_e2e_test.go <inari-server>/e2e/
cd <inari-server> && make export-openapi
kubectl -n inari port-forward svc/inari-server 18090:8080 &
kubectl -n inari port-forward svc/keycloak-service 18091:8080 &
E2E_BASE_URL=http://127.0.0.1:18090 \
E2E_KEYCLOAK_URL=http://127.0.0.1:18091 \
E2E_OPENAPI=$PWD/dist/openapi.yaml \
go test -tags=e2e ./e2e/ -run TestAPISchemaConformance -count=1 -v
```

### Console UI e2e

Requires a running golden-path stack. Mirror the workflow step: port-forward
console/server/Keycloak (18080/18090/18091), run the persona seed (idempotent
— also whitelists the browser origin on the `inari-ui` Keycloak client),
point the console chart's `keycloakUrl` at the forward, start
`lib/ui-proxy.mjs`, then run the Playwright suite:

```sh
node scripts/e2e/ui/seed/seed-personas.mjs   # personas + inari-ui whitelist
node scripts/e2e/lib/ui-proxy.mjs &   # merges console + API onto :8080
cd scripts/e2e/ui
npm ci
npx playwright install --with-deps chromium
npx playwright test --config playwright.config.ci.ts --grep @p0 --grep-invert @quarantine
```

Failure artifacts (screenshots/videos/traces, JUnit, HTML report) land in
`scripts/e2e/ui/test-results/` and `scripts/e2e/ui/playwright-report/`. See
`ui/README.md` for the layout, spec-author rules, and topology constraints.

### kubectl access

Prereqs: `docker`, `kubectl`, `kubelogin`. Runs a control-plane-only
scenario (docker etcd + kube-apiserver + Keycloak) — no kind needed:

```sh
bash scripts/e2e/kubectl/kubectl-access.sh
```
