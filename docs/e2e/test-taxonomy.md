# E2E test taxonomy

**Status:** normative target for the e2e migration (approved architecture plan
§3.3). One label taxonomy across every suite — Ginkgo, Playwright, Chainsaw —
so a stage (release gate, nightly, weekly, PostSync smoke) selects tests by
the same vocabulary everywhere. Companion document:
[environment-contract.md](environment-contract.md).

---

## 1. Label classes

### 1.1 Priority labels (required on every test)

| Label | Meaning | Gate consequence |
|---|---|---|
| `p0` | Release-critical path. Breakage means the candidate artifact set must not ship. | Runs in the release gate; failure blocks the Release PR |
| `p1` | Core feature behavior; important but with a tolerable workaround or narrow blast radius. | Nightly only; failure files an issue, does not block a release |
| `p2` | Extended/edge coverage. | Nightly only, same as `p1` |

Every test carries **exactly one** priority label. A test without a priority
label never runs anywhere — the stage filters (§3) select by priority, so an
unlabeled test is dead code. Suites should treat "no priority label" as a
lint error. The one deliberate exception is the manual-only `renderpath`
label (§1.5).

### 1.2 Surface labels (optional, additive)

Describe *what area* a test covers; used for ad-hoc selection and flake
triage, never for gating decisions on their own:

- `smoke` — minimal "is the stack alive" set. Also the PostSync-hook set.
- `rbac`, `settings`, `tenants` — UI surface areas (mirrors the
  `specs/<area>/` directory layout).
- `visual`, `a11y` — Playwright-only visual-regression and axe accessibility
  quality signals (W8). Every spec also carries `@p2`, so these labels select
  ad-hoc runs but never alter gating: both layers are nightly-only.
- Go stack suite phases map to surfaces implicitly by spec file
  (`tenant`, `cluster`, `rbac`, `policy`, `disruption`).

### 1.3 Execution-profile labels (phase 2)

| Label | Suite | Rule |
|---|---|---|
| `load` | k6 via k6-operator TestRuns — realized (W7) as the sequential `k6-run` legs of the e2e-stack template (`mode=weekly`; `scripts/e2e/load/`), not a Ginkgo/Playwright label | **Never** in PR or release gates; GitHub-scheduled weekly Argo run only |
| `fuzz` | Schemathesis via the `fuzz` leg of the e2e-stack template (`mode=nightly`; `scripts/e2e/fuzz/`), not a Ginkgo/Playwright label | **Never** in PR or release gates; nightly only, serialized after Ginkgo and Playwright; surfaces as the `fuzz` JUnit testsuite |
| `chaos` | LitmusChaos, realized (W9) as five sequential `chaos-run` legs of the e2e-stack template (`mode=weekly`, `weekly-suite=chaos|all`; `scripts/e2e/chaos/`), not a Ginkgo/Playwright label | **Never** in PR or release gates; dedicated env only. Manual chaos-only acceptance is supported. Recurring `weekly-suite=all` stays gated on three green scheduled nightlies + green weekly k6 and an enabled, restore-tested nightly reset; the cron remains `load` until then |

The kubeproxy/tunnel throughput target from the migration plan is
**deliberately dropped** (W7 D4): kubeproxy is disabled on the e2e env and
the tunnel chain stays docker-only — there is nothing on the env to load.
Revisit only if the tunnel is ever enabled there.

### 1.4 Lifecycle label

| Label | Meaning |
|---|---|
| `quarantine` | Known-flaky test under remediation. **Never runs in any gate**; runs in the nightly (with `include-quarantined` semantics). See §4. |

### 1.5 Manual-only label

| Label | Meaning |
|---|---|
| `renderpath` | Ginkgo `Label("renderpath")` (`stack/suite/labels.go` `LabelRenderPath`). The deliberate exception to the "exactly one priority label per spec" rule: the render-path validation flow mutates the stack **destructively** (render cutover + RGD teardown), so it must **never** be selected by a stage filter — neither the gate's `(p0 \|\| smoke) && !quarantine` nor the nightly's `p0 \|\| p1 \|\| p2` matches it. Runs manual-only via an explicit `--ginkgo.label-filter=renderpath` (the Ginkgo port of the old `-run TestRenderPath` targeted invocation). 13 specs in `scripts/e2e/stack/renderpath_test.go`. |

---

## 2. One mechanism per runner, one vocabulary overall

| Runner | Mechanism | Example |
|---|---|---|
| Go stack suite (Ginkgo v2 + Gomega) | `Label(...)` on specs, selected with `--label-filter` | `It("creates a tenant", Label("p0"), Label("tenants"), ...)` |
| Playwright UI suite | `@tag` in the test/describe title, selected with `--grep` / `--grep-invert` | `test("... @p0 @smoke", ...)` |
| Chainsaw | labels in test metadata, selected by workflow step (not by filter expression) | `smoke` set for PostSync hooks |

The Ginkgo `Label("p0")` ↔ Playwright `@p0` mapping is **1:1 by name** —
renaming a label is a cross-suite change. Chainsaw tests carry the same
label names in metadata.

### Quarantine mechanism migration (done)

The two suites quarantined differently before the taxonomy; they are now
unified:

- **Playwright:** `@quarantine` title tag — **unchanged**.
- **Go stack suite:** `suite.Quarantined(t, reason)` +
  `-args -include-quarantined` (`stack/suite/quarantine.go` +
  `internal/quarflag`) was **retired** in the Ginkgo restructure (PR #106) —
  replaced by `Label("quarantine")` and `--label-filter`. The gate never
  selects the label; the nightly always does. This is the same hard rule as
  inari-server's `flaky` build tag (which is unchanged — it is repo-native
  unit/integration gating, not part of this taxonomy).
- **inari-server `flaky` build tag:** unchanged, out of scope here.

---

## 3. Stage → selection matrix

| Stage | Ginkgo filter | Playwright filter | Chainsaw | Gating |
|---|---|---|---|---|
| **Release gate** (`E2E_MODE=release`, via thin `release-e2e.yaml` → Argo) | `(p0 \|\| smoke) && !quarantine` | `--grep "@p0\|@smoke" --grep-invert @quarantine` | `smoke` set only | **Yes** — blocks the Release PR |
| **Nightly** (GitHub schedule → Argo, `E2E_MODE=nightly`) | `p0 \|\| p1 \|\| p2` incl. `quarantine` | `--grep "@p0\|@p1\|@p2"` incl. `@quarantine` (`continue-on-error`) | all | No — signal + flake sweep |
| **Manual immutable debug** (dispatch-only `e2e-manual.yaml` → shared resolver → Argo) | `smoke`, or nightly `p0 \|\| p1 \|\| p2` with an explicit quarantine choice | matching smoke/nightly selection | matching mode | **No — NON-RELEASE / NON-GATING**; never scheduled-nightly, promotion, M0, load, chaos, or restore credit |
| **Upgrade** (`E2E_MODE=upgrade`, phase 2 — W5) | `(p0 \|\| smoke) && !quarantine` (the gate selection, re-run on the upgraded stack) | `--grep "@p0\|@smoke" --grep-invert @quarantine` | full bootstrap set, post-upgrade | **No — non-gating** (dispatch-only until activation); any gate flip requires a separate review |
| **Weekly** (GitHub schedule → Argo, `E2E_MODE=weekly`, phase 2) | — (W7 k6 + W9 Litmus are workflow legs, not suite labels. k6 runs for `weekly-suite=load|all`; five sequential chaos scenarios run for `chaos|all`, after successful/skipped k6. The default/cron remains `load` until the W9 activation gates.) | Chaos baseline/recovery `@smoke`; during-fault `@p0\|@smoke --grep-invert @quarantine` (NATS `@smoke` only). No standalone weekly Playwright shard | — | No |
| **PostSync hook** (ArgoCD PostSync after env sync) | `smoke` | `--grep @smoke` | `smoke` | Sync health only |

Notes:

- A manual immutable debug run uses the same smoke/nightly suites and shared
  environment serializer, but its `debug` candidate channel and artifact names
  make it ineligible for every release or activation gate. Smoke cannot enable
  quarantine; nightly records the include-quarantined choice explicitly.
- The gate **never** runs a quarantined test, in any suite. A quarantined
  test never blocks a release.
- HA is orthogonal to labels: `E2E_HA=1` adds the disruption legs as
  parallel DAG steps with their own `p0` specs.
- The api-schema conformance driver has no labels of its own; its gate-only
  JUnit is retained as `p0` evidence.
- `@p2 @visual` and `@p2 @a11y` join the existing two Playwright shards in the
  nightly. The priority filters exclude them from release, edge, upgrade, and
  smoke runs; they have no separate shards, workflow legs, or gates.
- `fuzz` is a nightly workflow leg, not a per-test label. Its `when` clause
  excludes every other mode, and its dependency expression runs it after both
  Ginkgo and Playwright regardless of their outcomes so a red suite does not
  starve the fuzz signal.
- `chaos` is a weekly workflow execution profile, not a per-test label.
  `weekly-suite=chaos` selects focused manual acceptance; `all` runs k6 then
  CNPG failover → Keycloak latency → NATS outage → OpenFGA latency/timeout →
  server replacement. `chaos-scenario` selects one named scenario or `all`;
  `negative-control` is deliberately excluded from `all` and fails its manual
  Argo leg after proving the outage and recovering. Each scenario emits a
  `chaos.<scenario>` JUnit wrapper plus raw ChaosResult/evidence. Recurring
  activation and reset/stability evidence are documented in
  `scripts/e2e/chaos/README.md`.
- **Upgrade is a stage, not a per-test label.** The `upgrade` stage
  (phase 2, W5) is realized as `E2E_MODE=upgrade` on the e2e-stack
  WorkflowTemplate: the run deploys the previous stable artifact set, writes
  a pre-upgrade fixture tenant, upgrades to the candidate artifacts, then
  re-selects the gate set above — no spec carries an `upgrade` label. The
  leg adds its own synthetic `upgrade` JUnit testsuite (fixture-survival
  assertion). Non-gating by construction; the release-gating flip is a
  second `argo submit` in `release-e2e.yaml`, a deliberate follow-up after
  ~2 weeks of stable runs (drill + unsuspension criteria:
  `gitops/e2e/README.md` §upgrade leg).
- Only same-repository release-please branches enter the gate; fork PRs and
  non-release branches skip without receiving secrets.

---

## 4. Quarantine lifecycle

Flake containment uses the same labels in Ginkgo, Playwright, and Chainsaw;
execution history and diagnostics stay in Argo Workflows and S3.

1. **Detect and file.** The GitHub-scheduled nightly resolves the reviewed RC
   candidate and runs the full surface, including quarantined tests. A human
   reviews failures/retries in Argo and the retained JUnit/Playwright output,
   then opens or dedupes an `e2e-flake` issue containing the test identity and
   Argo/S3 evidence links. Automatic flake mining from an external analytics
   service is intentionally retired; there is no replacement feed.
2. **Quarantine.** A human tags the test `quarantine` and records the issue and
   reason. The gate never selects it; the nightly continues to exercise it.
3. **Expiry.** `ui/quarantine-issues.mjs` implements the GitHub-only policy: 14
   days without human activity adds one warning; 30 days adds an escalation and
   `quarantine-overdue`. Bot comments never reset the clock. The sweep never
   closes issues or deletes tests.
4. **Budget visibility.** The same sweep counts Playwright `@quarantine` tags
   and Ginkgo quarantine labels, then maintains the pinned
   `[quarantine-budget]` issue. `QUARANTINE_BUDGET` defaults to 10.
5. **De-quarantine.** Remove the label and close the issue once the test has
   been stable in the nightly for about two weeks.

`ui/report-flakes.mjs` and external flake-feed credentials are retired.
`quarantine-issues.mjs` remains only for expiry and budget automation.

---

## 5. Result contract (immutable evidence)

Every suite leg writes portable JUnit XML and its native diagnostics:

```
/artifacts/{ginkgo,playwright,chainsaw,apischema,k6,fuzz}/junit.xml
/artifacts/out/junit.xml                    # one chaos-run leg; S3 key includes chaos/<scenario>/
/artifacts/out/candidate.json               # resolved tags, full commits, versions, and digests
/artifacts/out/run-outcome.xml              # synthesized result for aborted/early-failed runs
/artifacts/out/manifest.txt                 # run/mode/candidate/evidence index
```

- The `resolve` step verifies that flattened parameters equal the canonical
  candidate JSON, writes that JSON to the run ConfigMap, and archives it at
  `e2e/<workflow-uid>/candidate.json`.
- The `onExit` handler archives the manifest, run-outcome JUnit, candidate, and
  every available suite JUnit to S3, including failed and aborted runs.
- Playwright also retains HTML, JSON, screenshots, video, and traces.
- Schemathesis retains JUnit, VCR, JSON summary, schema/config, and crash/replay
  files under `e2e/<uid>/fuzz/`.
- k6 emits one plain pass/fail testcase per threshold. No image vulnerability
  scan JUnit or report is produced; cosign/provenance evidence remains required.
- Chaos emits `chaos.<scenario>` JUnit plus raw results and browser/domain
  evidence under `e2e/<uid>/chaos/<scenario>/`.
- Full JUnit, including skipped tests, remains unchanged in S3. Any future
  importer must treat skipped cases according to its own format contract and
  must not rewrite the archived original.
- Argo workflow history, S3 artifacts, and GitHub Issues are the operational
  record; no separate analytics backend is required.

Labels must survive into JUnit: Ginkgo emits labels natively and Playwright
keeps tags in test titles.

---

## 6. Current tag inventory (migration baseline)

Validated against the specs on 2026-11-12.

**Playwright** (`scripts/e2e/ui/specs/`):

| Spec | Tags | Notes |
|---|---|---|
| `smoke/access-tabs.spec.ts` | `@p0 @smoke` | the four RBAC tabs render their markers |
| `visual/key-pages.spec.ts` | `@p2 @visual` | four container-locked live-page screenshot baselines; nightly-only |
| `a11y/key-pages.spec.ts` | `@p2 @a11y` | axe WCAG 2.0/2.1 A+AA scans of the app shell, dashboard, all Access tabs, and org profile; nightly-only |
| `rbac/role-lifecycle.spec.ts` | `@p0 @rbac` (+ 3 `@quarantine` tests) | mutates `e2e-member`, must restore it role-less |
| `rbac/builtin-protection.spec.ts` | `@p0 @rbac` | built-in role 409s, tenant.admin guardrail |
| `rbac/role-gating-matrix.spec.ts` | `@p1 @rbac` | per-persona gating matrix |
| `settings/org-profile.spec.ts` | `@p1 @settings` | display-name write path + audit |
| `settings/git-config.spec.ts` | `@p1 @settings` | git write path via local provider (→ `E2E_GIT_URL`) |
| `tenants/onboarding.spec.ts` | `@p1 @tenants` | org creation; intentionally leaks the org |
| `tenants/switching.spec.ts` | `@p1 @tenants` | tenant switching; intentionally leaks the org |

**Go stack suite** (`scripts/e2e/stack/`): Ginkgo v2 labels per spec —
priority (`p0`/`p1`/`p2`), `smoke`, surface labels (`tenants`, `cluster`,
`rbac`, `policy`, `disruption`), and `quarantine`, all defined in
`suite/labels.go`; phases map to spec files (`tenant_test.go`,
`cluster_test.go`, …, `disruption` specs gated on `E2E_HA=1`). The
destructive render-path flow (`renderpath_test.go`) carries the manual-only
`Label("renderpath")` (§1.5) instead of a priority label. The Ginkgo
restructure (phase P1b, PR #106) assigned the labels; behavior was
preserved, only structure changed.

**Chainsaw** (`scripts/e2e/chainsaw/`, phase P1a): new — declarative
cluster-state assertions replacing `scripts/lib/verify.sh` + bootstrap/DR
smoke checks; carries the same labels via metadata; also runs as ArgoCD
PostSync hooks.
