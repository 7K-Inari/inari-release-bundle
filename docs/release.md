# Bundle release flow and release candidates

Only **inari-release-bundle** has a release-candidate channel. Server, agent, and UI keep their existing ordinary stable and edge pipelines; do not add component RC configuration, tags, publishers, or contract modes. A bundle RC is a moving sequence of immutable chart revisions whose component inputs are always published stable releases.

## Channel and artifact contract

| Channel | Version | Artifact | Bundle E2E selection |
|---|---|---|---|
| Edge | Existing per-commit forms | Existing per-repository edge publication | Never |
| Bundle RC | `X.Y.Z-rc.N`, N starts at 1 | Immutable GitHub prerelease and exact OCI **chart** versions | Schema-v2 lock of exact stable components |
| Stable | `X.Y.Z` | Existing stable chart and component artifacts | Ordinary strict stable mode, or verified promotion from the current green RC |

The bundle uses release-please manifest mode with `versioning: prerelease`, package `prerelease-type: rc.1`, and stable default `prerelease: false`. `release-please.yml` only maintains proposals; `release.yaml` remains the sole merged-release detector/publisher. Never hand-edit versions, generated manifests, release-please branches, or changelogs.

Every bundle E2E candidate contains exact **stable** server, agent, and console artifacts. Main, edge, latest, component RCs, and every other component prerelease are invalid; resolution errors never become a stable fallback.

| Component | Required stable artifacts |
|---|---|
| Server | `inari-server`, `inari-kubeproxy`, and runtime `inari-server-openapi` at `X.Y.Z` |
| Agent | Image at `vX.Y.Z` and Helm chart at `X.Y.Z`, including package `version`/`appVersion` parity |
| Console | `inari-ui-bundle` at `X.Y.Z`, plus its independently locked stable server-contract OpenAPI artifact |

## Prerequisites

1. Configure the existing GitHub App installation for `7K-Inari/inari-release-bundle` with metadata read, contents read/write, pull-requests read/write, and issues read/write. Set Actions variable `RELEASE_PLEASE_APP_ID` to its App ID and secret `RELEASE_PLEASE_APP_PRIVATE_KEY` to its private key; never print either value.
   `release-please.yml` and `chart-sync.yml` create same-job tokens scoped explicitly to that repository. Release-please tokens request contents/PR/issues writes, while chart-sync tokens request only contents write; both also request metadata read, expire after one hour, and are revoked at job end. There is no `GITHUB_TOKEN` fallback.
   App-authored Release PR `opened`/`synchronize` events and chart-sync pushes must trigger their existing downstream workflows. The chart-sync push remains subject to repository rulesets. Static tests do not prove this event flow; live validation requires separate owner approval. Retiring any previous PAT is a separate owner decision.
2. Configure `ARGO_TOKEN` here as the **full** `Bearer …` value for the namespace-scoped `e2e-submitter` ServiceAccount.
3. Apply the Argo WorkflowTemplate/RBAC changes before opening the first bundle RC PR.
4. For local lock creation, install `gh`, `git`, Helm, ORAS, `jq`, and yq v4. Authenticate with `gh auth login` and, if registry policy requires it, `oras login ghcr.io`.
5. After the first real green RC run, add its actual candidate/integration contexts to branch protection. Copy context names from that run; do not guess them.
6. Delete the retired Actions evidence-service secret and Vault entry only after the merged manifests are applied. External evidence-service cleanup remains an owner decision.

## Create an RC window

### 1. Select published stable components

Choose existing stable GitHub Releases and published signed artifacts. The flow creates no component release. Versions below are examples:

```sh
cd inari-release-bundle
scripts/rc-candidate.sh lock \
  --server 4.1.0 \
  --agent 0.5.1 \
  --console 2.0.0 \
  --output rc-candidate.lock.json
jq . rc-candidate.lock.json
```

The helper requires a non-draft, non-prerelease GitHub Release for each component. It resolves exact source tags to full commits, resolves and checks every OCI digest, inspects the digest-pulled agent chart, and runs the console's own snapshot drift check against its digest-pulled server contract.

The schema-v2 lock records the console contract's `serverContractVersion`, source tag/SHA, and OpenAPI digest independently of the selected runtime server. Those versions may differ; numerical equality is not a compatibility check. The full E2E pair remains the gate.

The lock is canonical sorted-key JSON with a trailing newline. Its SHA-256 hash is written to every chart's `inari.io/candidate-lock-hash` annotation. Review pins, lock, and annotations together.

### 2. Request the RC through release-please

In a normal reviewed PR, set top-level `prerelease` to `true`, keep the generated lock, and set only chart channel metadata:

```sh
scripts/rc-candidate.sh channel --channel rc
git diff -- release-please-config.json rc-candidate.lock.json 'charts/*/Chart.yaml'
```

Use a releasing conventional title such as `fix(release): request bundle RC`. Starting a new RC window removes any completed `rc-promotion.lock.json`; it never edits a version. Release-please then generates the grouped RC Release PR and owns `X.Y.Z-rc.1`, subsequent RC revisions, and changelogs.

Chart annotations are required because release-please 17.6.0's grouped commit splitter ignores root-only config/lock changes. `always-update` does not create a candidate without a package change. Tracked chart metadata provides that input without becoming a version-bump mechanism.

Confirm that:

- all four bundle charts have RC versions but server/console appVersions remain stable and equal to the lock;
- console `bundle.tag` and platform `agent.recommended` equal the stable lock;
- every chart has `inari.io/release-channel: "rc"`, the current lock hash, and `inari.io/package-provenance: "exact-source-deterministic-v1"`;
- no component repository gained RC configuration or artifacts.

### Publisher-only package fixes

A merged workflow/scripts-only fix has no chart-scoped commit, so release-please intentionally creates no proposal. To publish that fix as a new immutable RC, add `inari.io/package-provenance: "exact-source-deterministic-v1"` to all four charts in a normal reviewed PR. This records the shared deterministic publisher contract as machine-readable chart/OCI provenance; do not use an empty commit, a comment-only diff, a channel toggle, or a hand-edited version as a trigger.

The annotation remains in raw and normalized `Chart.yaml` content and therefore intentionally moves both `packageDigest` and `contentDigest`. The schema-v2 lock and every stable component pin remain unchanged. Release-please owns the next strict `rc.N`; the resulting Release PR requires fresh exact-head full E2E and normal publication, while historical RC packages remain immutable.

### 3. Review the required E2E gate

On `opened`, `reopened`, and every `synchronize`, `release-e2e.yaml` calls `e2e-candidate.yaml`, which:

- stops stale same-PR Argo runs before resolution and revalidates the PR head before submission;
- resolves one immutable candidate and runs server integration at the locked stable source commit;
- verifies stable releases, source commits, digests, console snapshot compatibility, and chart parity;
- submits exact parameters to the existing Argo `e2e-stack`;
- verifies server, kubeproxy, runtime and contract OpenAPI, agent, and console signatures by digest;
- installs the agent from a local digest-verified chart package and checks live image IDs;
- runs gate Ginkgo, API-schema, Playwright, and HA coverage excluding quarantine;
- posts candidate/result details, Argo identity, Actions artifacts, and the S3 prefix to the PR.

All candidate images and OCI artifacts are sourced directly from their exact
upstream GHCR tags and locked digests, preserving both platform children. Cosign
verification of server, kubeproxy, runtime and contract OpenAPI, agent, and UI
bundle remains mandatory. Harbor-based image vulnerability scanning is removed
from the release process: **no vulnerability-scan coverage remains**, and no scan
JUnit, skipped-scan substitute, or vulnerability report is produced. Historical
evidence is retained, but a future green run needs a fresh exact-head candidate
and cannot retroactively validate an older failed candidate.

A maintainer may merge a green RC Release PR to publish immutable bundle RC charts. RC publication never moves `latest` or major/minor aliases.

## Refresh the moving RC

### Automatic server/console refresh

After an ordinary server or UI stable publisher finishes, its existing exact `appversion-bump` dispatch reaches `chart-sync.yml`. While RC mode is active, that workflow:

1. updates only the triggering stable pin (`appVersion`, and console `bundle.tag` for UI);
2. reads the other current pins and resolves the complete schema-v2 lock;
3. updates all four chart lock-hash annotations;
4. creates one `fix(...)` commit on main containing every changed pin, lock, and annotation;
5. pushes with its repository-scoped GitHub App installation token, causing release-please to synchronize the RC Release PR and trigger fresh E2E.

The workflow is serialized and records its base main SHA. If main moves before push, it aborts without pushing; rerun against the newest main. Any missing/non-stable release, artifact, digest, contract, or chart validation failure likewise produces no push. In stable mode, chart sync retains its existing pin-only behavior and does not create an RC lock.

### Manual refresh and repair

Agent's stable publisher has no bundle dispatch, so use the bundle's exact-version manual path after agent publication. The same path repairs missed server/UI dispatches:

```sh
# Server hotfix or missed dispatch
gh workflow run chart-sync.yml --repo 7K-Inari/inari-release-bundle \
  -f chart=inari-server -f version=3.1.1

# Console repair
gh workflow run chart-sync.yml --repo 7K-Inari/inari-release-bundle \
  -f chart=inari-console -f version=2.0.1

# Agent stable refresh
gh workflow run chart-sync.yml --repo 7K-Inari/inari-release-bundle \
  -f chart=inari-agent -f version=0.5.2
```

Re-dispatching the current version still regenerates RC lock metadata, allowing lock-only repair. A fully identical result is a no-op. No autonomous latest polling or component pipeline change is used.

### Hotfix example

If the RC selects server `3.1.0` and E2E fails:

1. Fix server through its normal main/review process.
2. Publish ordinary stable server `3.1.1`; do not create a server RC.
3. The existing server publisher dispatches exact stable `3.1.1` after publication.
4. Bundle chart sync atomically updates server `appVersion`, the server image/kubeproxy/runtime-OpenAPI source and digest metadata, the lock, and all chart hash annotations. Agent and console selections remain unchanged.
5. Release-please advances the bundle RC revision and `synchronize` starts fresh full E2E. Only the new green head can be published or promoted.

Each new PR head supersedes stale same-PR runs. Published OCI artifacts are never mutated or retagged.

## Manual immutable debug stacks — NON-RELEASE / NON-GATING

`e2e-manual.yaml` is a separate dispatch-only caller for an exact immutable base
bundle and optional temporary component overrides. It never selects release,
upgrade, weekly, chaos, reset, restore, or promotion modes, has no schedule or
issues write permission, and serializes through `e2e-manual` plus the existing
Argo `e2e-env-lock`. GitHub permits at most ten dispatch inputs, so the three
component groups are nested under one validated `debug-overrides` object rather
than exposed as twelve top-level inputs.

| Input | Default | Contract |
|---|---|---|
| `channel` | `rc` | Base bundle chart channel `rc` or `stable`; stable+nightly is invalid |
| `bundle-ref` | required | Full 40-hex bundle commit, never a branch |
| `bundle-tag` | empty | Optional exact `inari-server-vX.Y.Z-rc.N` resolving to the bundle commit |
| `mode` | `smoke` | `smoke` or `nightly`; no other execution mode |
| `ha` | `false` | Existing environment-wide HA behavior only |
| `include-quarantined` | `false` | Nightly-only; forced false for smoke and recorded in evidence |
| `run-integration` | `true` | Source-pinned server integration |
| `run-tunnel` | `false` | Digest-pinned kubeproxy/agent tunnel chain |
| `debug-overrides` | empty | JSON object containing complete `server`, `agent`, and/or `console` groups |
| `debug-reason` | empty | Required bounded, single-line, non-secret human reason with any override |

The lock path remains fixed at `rc-candidate.lock.json`; overrides never mutate
that lock, chart annotations, stable pins, or the base bundle. Each group rejects
unknown/missing fields, empty values, oversized input, wrong repositories,
short/uppercase commits, malformed digests, latest/tag-only references, and mixed
grouped/individual forms. Source tags are optional but must resolve to the exact
commit when present.

- `server`: `version`, `sourceSha`, optional `sourceTag`, `imageRef`,
  `kubeproxyRef`, and `openApiRef`. Artifact repositories are respectively
  `inari-server`, `inari-kubeproxy`, and `inari-server-openapi`.
- `agent`: `version`, `sourceSha`, optional `sourceTag`, matching `chartVersion`,
  `imageRef`, and `chartRef` in `inari-agent` and `charts/inari-agent`. The
  digest-pulled chart must have the exact chart version and an appVersion equal
  to the frozen image tag, including a v-prefix when present.
- `console`: `version`, `sourceSha`, optional `sourceTag`, `imageRef`,
  `serverContractVersion`, `serverContractSourceSha`, optional
  `serverContractSourceTag`, and `serverContractOpenApiRef`. The UI package and
  digest-pulled contract must agree with this exact relationship.

Every artifact ref has the form `ghcr.io/7k-inari/<expected>:TAG@sha256:DIGEST`.
Resolution requires the tag to resolve to the supplied digest and an exact OCI
source revision or accepted signed-provenance binding to the supplied commit.
If the publisher exposes neither, resolution stops with a bounded publisher
repair request. Temporary and edge tags are accepted only with their matching
digest; execution never resolves them again.

The trusted resolver runs from the manual caller SHA on main while chart content
comes from `bundle-ref`. Base resolution uses the ordinary strict stable path.
With overrides, the resulting `componentChannel=debug` candidate records the
base candidate ID, overridden components, and resolver control SHA. Its candidate
ID covers all of them and is deterministic across attempts; the human reason and
run coordinates remain evidence metadata, not artifact identity. Argo
independently checks manual provenance, every flattened ref/tag/digest, mode,
quarantine choice, and mandatory cosign. Env-prep, agent installation, and the
kubectl tunnel consume the frozen full refs without adding or removing prefixes.

Debug evidence uses `debug-candidate-<run>-<attempt>` and
`debug-candidate-result-<run>-<attempt>`, prominently marked **NON-RELEASE /
NON-GATING**. Success supplies no release, promotion, M0, scheduled-nightly,
load, chaos, or restore credit and cannot satisfy a green-RC promotion receipt.
Manual API-schema behavior is unchanged: no API-schema leg is silently added to
nightly. Live use requires separately reviewed exact coordinates and shared-env
serialization; implementation alone performs no live dispatch.

## Read evidence and schedules

For run `<run-id>` attempt `<attempt>`, download:

- `rc-candidate-<run-id>-<attempt>`: `candidate.json` and the PR summary table;
- `rc-candidate-result-<run-id>-<attempt>`: final conclusion, integration result, candidate/lock/head/run identity, Argo name/UID, S3 prefix, and evidence hashes;
- `argo-diagnostics-<run-id>-<attempt>`: a reduced structured JSON containing only failed/onExit node identity and phase plus the explicit `diagnostics-summary` output parameter, with best-effort failed-pod native logs and small text evidence. The onExit pod derives that parameter from collected JUnit and the known run outcome using bounded XML parsing, with failed/error test identities, sanitized bounded messages, suite counts, and truncation metadata. GitHub reads it from the onExit node's `outputs.parameters` (or an explicitly exported workflow-level `status.outputs` representation, never assumed); duplicate representations must be identical or the summary is rejected. A `generationError` fallback contains only bounded generator exit code, availability/writability flags, and a generic error class, with `failedSpecEvidence: false`; it is never failed-spec evidence. The full raw workflow, arbitrary parameters, and argo cp/native-log success are neither uploaded nor required. Collection uses the existing secured Argo connection and runs before the candidate gate where practical. **Argo's graph alone determines the gate**: diagnostics collection, copy, sanitization, or upload failures emit visible warnings/degraded status but never turn an otherwise successful Argo run red, and never suppress an Argo failure. The sanitizer runs from the exact `github.sha` `control-diagnostics` checkout, independently of the selected bundle ref. Sanitization before any upload remains mandatory: raw logs and rejected files are never uploaded, while other sanitized partial evidence remains available. Only numeric outcomes, counts, and report paths are printed to logs and the PR result. Pattern-based redaction cannot prove that every secret is detected, so review artifacts before sharing.

The candidate records stable release URLs, source tags/full SHAs, all component and console-contract digests, exact bundle source, chart package or published OCI digests, and normalized `contentDigest` values. Candidate IDs exclude run-attempt coordinates, so an unchanged same-head retry retains its ID.

Candidate `packageDigest` resolution and `release.yaml` publication use one exact-source raw packaging path. Both archive the selected full commit, build dependencies, pin only the generated `Chart.lock` timestamp, set extracted/dependency filesystem mtimes to epoch, and run Helm package. The publisher copies and pushes the exact package bytes hashed by that shared path; it does not maintain a second normalization implementation.

After Helm packaging, the shared canonicalizer changes only the **outer tar member order** for packages containing expanded chart dependencies and the gzip wrapper's nonfunctional timestamp/OS fields. The post-package canonicalizer leaves dependency-free package bytes byte-for-byte untouched. Entry bytes and relevant tar metadata (including modes, ownership, and timestamps), parent content, and dependency content/version/repository declarations remain hashed; unsafe, duplicate, traversal, and special entries fail closed before replacement. This removes Helm's nondeterministic dependency-member iteration without changing schema-v2 lock semantics or hiding functional changes.

The real local multi-dependency regression runs in CI under Helm v4.3.1 and needs no chart-repository network access:

```sh
node --test scripts/tests/rc-candidate-helm.test.mjs
```

It covers independent clean checkouts, separate publisher CLI processes, byte-identical candidate/publisher raw packages for dependency-free and dependency-bearing charts, the reviewed RC2 fixed package vector, raw and normalized packages, candidate identity, functional parent/dependency changes, unchanged nondependency controls, archive adversaries, and concurrent/failure cleanup. CI uploads its clearly test-only `rc-digest-regression-evidence-*` bundle on success or failure; this is not an RC candidate/result artifact.

```sh
gh run download <run-id> --repo 7K-Inari/inari-release-bundle \
  --name rc-candidate-<run-id>-<attempt>
gh run download <run-id> --repo 7K-Inari/inari-release-bundle \
  --name rc-candidate-result-<run-id>-<attempt>
jq . candidate.json candidate-result.json
```

Argo archives enriched `candidate.json`, `manifest.txt`, `run-outcome-junit.xml`, suite JUnit, Playwright HTML/JSON/traces, fuzz/chaos evidence, and native diagnostics under `e2e/<workflow-uid>/`. `release.yaml` also emits `chart-release.json` with channel, lock hash, `packageDigest` (the exact Helm package/OCI layer bytes), `digest` (the separate OCI manifest), normalized `contentDigest`, and promotion provenance when applicable. Before recording that evidence, the publisher pulls the exact published chart version and requires its package bytes and SHA-256 to equal the pushed package.

Scheduled behavior is deliberate:

- With `prerelease: false`, nightly/weekly/upgrade report **RC channel inactive** and skip candidate/Argo work successfully. Nightly quarantine maintenance still runs.
- With RC active, they select only the highest **published** immutable `inari-server-vX.Y.Z-rc.N` tag matching the active lock and chart metadata, using arbitrary-precision SemVer ordering.
- An active lock without a matching published RC fails the non-blocking schedule red. It never selects stable, main/edge, an older lock, or a lower RC merely to stay green.
- Existing nightly p0/p1/p2, quarantine, HA, fuzz, integration, tunnel, and weekly load/chaos policy remains unchanged.

## Rerun

For an infrastructure flake on the same Release PR head:

```sh
gh run rerun <run-id> --failed --repo 7K-Inari/inari-release-bundle
```

Do not follow newer artifacts midway through a rerun. The PR head, lock, source commits, and digests are unchanged, so candidate identity is retained. Scheduled reruns download `rc-candidate-<run-id>-1` and fully revalidate its exact tag/SHA and OCI digests even if a newer RC was published. If first-attempt evidence is unavailable or expired, start a new run instead.

## Repair failures

| Failure | Required repair |
|---|---|
| Missing, draft, or prerelease component Release | Select a published ordinary stable release; never rename an edge/component RC tag |
| Artifact not ready after a Release appears | Retry the exact-version chart-sync repair later; failed resolution pushes nothing |
| Moved source tag or digest mismatch | Treat the tag as moved; select a different stable release |
| Console contract version/source/digest mismatch | Repair the explicit lock from a stable console release and its actual stable contract |
| Console snapshot drift | Run the UI's normal stable contract-sync process and publish a new stable UI; do not add an RC contract mode |
| Agent chart version/appVersion or recommendation mismatch | Run exact stable `inari-agent` chart sync; never use `latest` or a tag-only install |
| Server/console appVersion or `bundle.tag` mismatch | Run exact stable chart sync for the owning component |
| Channel/candidate-hash mismatch | Regenerate channel/lock metadata; do not edit a release-please version |
| Candidate `packageDigest` differs from the published OCI layer | Repair the shared packager through a normal source PR and publish a new RC after fresh exact-head E2E; never repair, delete, or retag the existing RC |
| Signature/SBOM/provenance failure | Repair the stable artifact publisher; do not disable verification |
| Integration/E2E failure | Select a fixed stable component or fix the owning component/bundle through its normal process |
| Superseded or stale result | Review only the newest PR-head candidate/result |
| Token/RBAC failure | Check the presence of `RELEASE_PLEASE_APP_ID` and `RELEASE_PLEASE_APP_PRIVATE_KEY` without logging their values, the existing App installation's repository scope and permissions, and `ARGO_TOKEN` submit/status/stop permissions; never add an Actions-token fallback |
| Inactive schedule | This is an intentional skip; activate an RC window before expecting scheduled RC selection |
| Expired green-run artifacts | Rerun the still-current head or create a fresh RC; S3 links alone cannot authorize promotion |

## Promote only the current green RC

A green RC never promotes automatically. Promotion is provenance verification, not a new stable-component selection. This implementation rehearsal never merges a stable Release PR.

1. Identify the current green RC PR, exact head, and successful `release-e2e` run/attempt. In a clean checkout of that RC head, generate the receipt:

   ```sh
   PR=<rc-release-pr>
   RUN_ID=<successful-release-e2e-run>
   RUN_ATTEMPT=<attempt>
   RC_SHA=$(gh pr view "$PR" --repo 7K-Inari/inari-release-bundle --json headRefOid --jq .headRefOid)
   GITHUB_REPOSITORY=7K-Inari/inari-release-bundle \
     scripts/rc-candidate.sh promote \
       --pr "$PR" --bundle-ref "$RC_SHA" \
       --run-id "$RUN_ID" --run-attempt "$RUN_ATTEMPT" \
       --output rc-promotion.lock.json
   jq . rc-promotion.lock.json
   ```

2. The helper requires the successful PR workflow at that exact head, matching candidate/result artifacts and hashes, successful source-pinned integration, Argo UID/S3 evidence, the current main component lock, and unchanged normalized chart content. Missing, failed, superseded, wrong-head, or expired evidence fails closed.
3. In a normal reviewed promotion-request PR, add the receipt, set top-level `prerelease: false`, and run:

   ```sh
   scripts/rc-candidate.sh channel --channel stable
   git diff -- release-please-config.json rc-candidate.lock.json rc-promotion.lock.json 'charts/*/Chart.yaml'
   ```

   Stable channel changes preserve the lock hash and receipt. Do not clear the lock or derive a different component set.
4. Release-please changes the proposal to stable base versions. For every chart, the stable version must equal the receipt's RC version with exactly `-rc.N` removed. Any functional chart/content change, non-suffix version change, or component lock change invalidates promotion.
5. The stable Release PR runs fresh full stable E2E. The resolver downloads and verifies the original green evidence again, requires identical stable components and normalized content, and records `promotedFrom` candidate/receipt identity. It does not independently reselect components.
6. Only the existing human stable Release PR merge publishes stable charts. Component versions do not change and no component promotion occurs.

A later component stable release or bundle functional change moves/invalidates the RC and requires fresh green E2E. Once exact stable promotion tags exist, the completed receipt does not force later ordinary stable releases to be RC promotions. Starting another RC window removes that completed receipt.

## Abandon and clean up

Close stale RC/promotion proposals without deleting published artifacts or evidence, and stop stale Argo runs. To abandon a pending promotion, return to RC mode and regenerate the lock from current stable pins; never hand-edit generated versions/changelogs. If green evidence expired, rerun the same still-current head or create a fresh RC.

Retain immutable RC charts through stable promotion and the owner-approved audit window. Never retag an existing artifact, mutate a published OCI version, or move `latest`/major/minor aliases to an RC. No mutable `rc` OCI alias or automatic deletion is implemented.

## Implementation handoff (2026-12-08)

Repository tests and static workflow/Argo validation do not prove a live release. No bundle RC artifact or E2E success is claimed here.

- Bundle implementation: [PR #185](https://github.com/7K-Inari/inari-release-bundle/pull/185)
- Operator documentation: [inari-docs PR #30](https://github.com/7K-Inari/inari-docs/pull/30)
- Server #236, agent #99, and UI #234 remain closed unmerged because component RCs are out of scope.

Remaining live steps are human review/merge of implementation PRs with stable default `false`, owner token/RBAC validation, schema-v2 activation with existing stable components, and a non-stable bundle RC rehearsal. Capture opened/synchronize checks, lock/candidate/result IDs, Argo UID/S3 evidence, signature/suite/HA results, scheduled selection/rerun identity, and stale-run supersession. Do not cut a component release solely for rehearsal and stop before every stable Release PR merge.
