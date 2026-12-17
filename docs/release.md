# Bundle release flow

Only **inari-release-bundle** has stable, RC, and edge chart channels. Server, agent, and console keep their existing stable and edge pipelines; component RCs are not created. Publication and deployment remain separate, human-reviewed decisions.

## Channel and artifact contract

| Channel | Version | Publication | Validation |
|---|---|---|---|
| Edge | Existing per-commit forms | Existing automatic edge publishers | Normal repository CI; never selected as a Release PR component |
| Bundle RC | `X.Y.Z-rc.N`, starting at 1 | Immutable chart versions after a maintainer merges the RC Release PR | Exact Release PR head, RC chart metadata, ordinary stable components |
| Stable | `X.Y.Z` | Immutable chart versions after a maintainer merges the stable Release PR | Exact Release PR head, stable chart metadata, ordinary stable components |

Release-please manifest mode owns versions and Release PRs. Maintainers must not hand-edit generated versions, manifests, tags, or changelogs. A Release PR merge is the publication gate; there is no automatic stable promotion and no component promotion.

The selected Release PR commit is the candidate. There is no `rc-candidate.lock.json`, promotion receipt, custom lock-hash annotation, or normalized `contentDigest`. RC and stable validation use the same direct resolution path:

1. Read chart versions and stable pins from the exact bundle commit.
2. Require all four chart versions to match the selected channel and every component version to be strict stable SemVer.
3. Require server/console `appVersion`, console `bundle.tag`, and platform `agent.recommended` to agree.
4. Resolve the ordinary non-draft, non-prerelease GitHub Releases and full source commits for server, agent, console, and the console's declared server contract.
5. Resolve every required OCI tag to a digest, then verify again before execution so a moved tag fails closed.
6. Verify the digest-pinned agent chart version/appVersion and the console's own OpenAPI snapshot drift check.

Execution uses exact `tag@digest` references. Main, edge, latest, component RCs, and tag-only installs are invalid.

## Required artifacts

| Component | Required stable artifacts |
|---|---|
| Server | `inari-server`, `inari-kubeproxy`, and runtime `inari-server-openapi` at `X.Y.Z` |
| Agent | Image at `vX.Y.Z` and Helm chart at `X.Y.Z`, with chart version/appVersion parity |
| Console | `inari-ui-bundle` at `X.Y.Z`, plus its independently declared stable server-contract OpenAPI artifact |

The console contract version may differ from the runtime server version. Numerical equality is not a compatibility check; the contract snapshot check and full E2E pair are required.

## Prerequisites

1. Configure the existing GitHub App installation for `7K-Inari/inari-release-bundle` with metadata read, contents read/write, pull-requests read/write, and issues read/write. Set Actions variable `RELEASE_PLEASE_APP_ID` and secret `RELEASE_PLEASE_APP_PRIVATE_KEY`; never print either value.
2. Configure `ARGO_TOKEN` here as the full `Bearer …` value for the namespace-scoped `e2e-submitter` ServiceAccount. It is the only release-gate credential forwarded to `inari-tests`.
3. Keep the app-of-apps E2E pointers on `7K-Inari/inari-tests`; do not point them back to this bundle for test code.
4. For local validation, install `gh`, `git`, Helm, ORAS, `jq`, and yq v4. Authenticate with `gh auth login` and, if registry policy requires it, `oras login ghcr.io`.
5. Add the actual green candidate/integration contexts from the live release-smoke run to branch protection. Do not guess context names.

## Update stable component pins

Server and console publishers dispatch their exact stable versions after publication. Agent uses the manual exact-version repair path. `chart-sync.yml` updates only:

- server or console `appVersion`;
- console `bundle.tag`;
- platform `agent.recommended`.

It does not regenerate a lock, edit chart versions, or change normalized package metadata. Each update is one atomic commit with a base-main check; a moved main aborts before push. Missing releases, artifacts, or compatibility evidence fail resolution later without creating replacement artifacts.

Manual examples:

```sh
gh workflow run chart-sync.yml --repo 7K-Inari/inari-release-bundle \
  -f chart=inari-server -f version=4.1.7

gh workflow run chart-sync.yml --repo 7K-Inari/inari-release-bundle \
  -f chart=inari-console -f version=2.2.0

gh workflow run chart-sync.yml --repo 7K-Inari/inari-release-bundle \
  -f chart=inari-agent -f version=0.7.0
```

A component hotfix follows its owning repository's normal stable release process. Never rename an edge tag or create a component RC to satisfy the bundle gate.

## Release PR validation

`.github/workflows/release-e2e.yaml` is a thin caller for `7K-Inari/inari-tests/.github/workflows/release-smoke.yaml`. It:

- runs only for same-repository release-please PRs or an explicit full-SHA repair dispatch;
- resolves the selected commit directly, with no lock or receipt input;
- runs source-pinned server integration;
- submits `mode=release`, `ha=false`, and `include-quarantined=false` to the existing persistent Argo environment;
- requires digest verification and exact candidate/parameter agreement;
- publishes a final immutable result artifact.

HA remains out of the normal release gate. Any separately scheduled HA, load, fuzz, chaos, or upgrade work is diagnostic-only unless a maintainer explicitly adds a required gate later. Normal service PR feedback does not create kind clusters or bootstrap a live environment.

Candidate and result artifacts are:

- `release-candidate-<run>-<attempt>`: exact resolved components, source commits, chart versions, and OCI digests;
- `release-candidate-result-<run>-<attempt>`: conclusion, integration result, candidate/head/run identity, Argo name/UID, S3 prefix, and evidence hashes;
- `argo-diagnostics-<run>-<attempt>`: bounded, sanitized summaries only.

Raw workflow JSON and raw failure logs are not uploaded. Diagnostics collection, sanitization, or upload degradation is visible but non-gating; Argo's graph determines the gate. Review sanitized artifacts before sharing because pattern-based redaction cannot prove that every secret is detected.

## Read-only preflight

From a sibling checkout:

```sh
make -C ../inari-tests preflight \
  BUNDLE_DIR="$PWD" \
  BUNDLE_REF="$(git rev-parse HEAD)" \
  CHANNEL=rc
```

Preflight performs shell/Helm checks, deployment-drift audit, direct candidate resolution, chart publication dry-runs, and offline Argo lint when available. It never pushes, opens a PR, submits Argo, or changes the environment. No real OCI collision rehearsal is permitted; collision behavior is covered by fake registries in `inari-tests/release-tests/publish-chart_test.sh`.

## Publication and OCI immutability

`release.yaml` and `edge.yml` call `scripts/publish-chart.sh`. For each chart/version the publisher:

1. packages the chart with normalized non-semantic archive metadata and records `packageDigest`, the SHA-256 of the selected package bytes;
2. pulls the target version first and compares canonical chart content, including for legacy non-deterministic Helm packages;
3. fails on an existing version with different chart content;
4. treats equivalent existing content as idempotent and preserves its original package bytes/digest, never as a new publication;
5. recognizes only explicit registry absence responses and propagates DNS, authentication, throttling, ambiguous HTTP, and other uncertain errors;
6. never overwrites or retags an existing OCI version;
7. pulls after an actual push and requires exact byte equality before recording the OCI manifest digest.

`packageDigest` and the OCI manifest `digest` are operational publication evidence. They are not a normalized chart-content identity and must not be used to waive E2E or promote an RC to stable.

Chart signing, broader kubeconform coverage, and dependency-policy changes are deferred. Do not substitute RC artifacts for missing stable artifacts. Stable OCI source conversion and stable deployment PR automation remain deferred until separately approved.

## Rerun and repair

For an infrastructure flake on an unchanged Release PR head:

```sh
gh run rerun <run-id> --failed --repo 7K-Inari/inari-release-bundle
```

A rerun reuses the workflow definitions pinned by that run. If `inari-tests` or the caller changed, start a fresh dispatch so the new definition is exercised. Never follow newer artifacts midway through a rerun.

| Failure | Required repair |
|---|---|
| Missing, draft, or prerelease component Release | Select an existing ordinary stable release; do not rename an edge/component RC tag |
| Artifact missing or not ready | Retry the exact-version sync later; do not publish a substitute artifact |
| Moved source tag or OCI digest mismatch | Treat the tag as moved; select a different stable release or repair the owning publisher |
| Console contract mismatch or snapshot drift | Use the UI's normal stable contract-sync and publication process |
| Agent chart version/appVersion mismatch | Repair exact stable agent chart sync; never use `latest` |
| Pin/appVersion/bundle.tag mismatch | Run exact stable chart sync for the owning component |
| Existing OCI version has different bytes | Stop; never delete, replace, or retag it |
| Integration/E2E failure | Fix the owning component or bundle through its normal review process and rerun the exact new head |
| Superseded result | Review only the newest Release PR-head candidate and result |

## Deployment boundary

Stable publication and production deployment are separate approvals. A future stable publisher may open a reviewed `deploy/stable` PR, but it must never auto-merge. Deployment rollback should use Git revert, not release mutation. That deployment PR automation is not enabled here.

No stable Release PR merge, RC publication, production OCI conversion, or production deployment is implied by a green validation run.
