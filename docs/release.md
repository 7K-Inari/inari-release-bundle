# Bundle release flow and release candidates

Only **inari-release-bundle** has a release-candidate channel. Server, agent, and UI remain stable-only: do not add RC settings, RC publishers, or RC contract modes to their repositories.

## Channels

| Channel | Version | Artifact | Bundle E2E selection |
|---|---|---|---|
| Edge | Existing per-commit forms | Existing per-repository edge publication | Never |
| Bundle RC | `X.Y.Z-rc.N`, N starts at 1 | Immutable GitHub prerelease and exact OCI **chart** versions | Reviewed lock of exact stable components |
| Stable | `X.Y.Z` | Existing stable chart and component artifacts | Explicit stable Release PR mode |

The bundle uses release-please manifest mode with `versioning: prerelease`, package `prerelease-type: rc.1`, and stable default `prerelease: false`. `release-please.yml` only maintains proposals; `release.yaml` remains the sole merged-release detector/publisher. Never hand-edit versions, generated manifests, or changelogs.

Every bundle E2E candidate contains exact **stable** server, agent, and console artifacts. This is an explicit reviewed selection, not a stable fallback. Main, edge, latest, component RCs, and other prereleases are invalid.

| Component | Required stable artifacts |
|---|---|
| Server | `inari-server`, `inari-kubeproxy`, and `inari-server-openapi` at `X.Y.Z` |
| Agent | image at `vX.Y.Z` and Helm chart at `X.Y.Z` |
| Console | `inari-ui-bundle` at `X.Y.Z` |

## Prerequisites

1. Configure `RELEASE_PLEASE_TOKEN` in this bundle repository so generated Release PR `opened` and `synchronize` events trigger checks. `GITHUB_TOKEN`-created events are not valid proof.
2. Configure `ARGO_TOKEN` here as the **full** `Bearer …` value for the namespace-scoped `e2e-submitter` ServiceAccount.
3. Apply the Argo WorkflowTemplate/RBAC changes before opening the first bundle RC PR.
4. After the first real green RC run, add its actual candidate/integration contexts to branch protection. Copy context names from that run; do not guess them.
5. Delete the retired Actions evidence-service secret and Vault entry only after the merged manifests are applied. External evidence-service cleanup remains an owner decision.

## Select stable components

Choose existing published stable releases; no component release is created by this flow. Authenticate to GHCR if local policy requires it, then generate the reviewed lock (versions below are examples):

```sh
cd inari-release-bundle
oras login ghcr.io
scripts/rc-candidate.sh lock \
  --server 4.1.0 \
  --agent 0.5.1 \
  --console 2.0.0 \
  --output rc-candidate.lock.json
jq . rc-candidate.lock.json
```

The helper resolves every stable source tag to a full commit and every artifact tag to a digest. It also writes the canonical lock hash into each chart's `inari.io/candidate-lock-hash` annotation. Review the lock and annotation diff together. It never chooses latest or a moving channel.

The console source commit's `package.json.inariServerSpecVersion` must itself be strict stable. It may differ from the selected server version: the existing stable UI gate permits stable/stable pairs, and E2E tests the actual selected pair. The exact contract version is recorded in candidate evidence.

## Create the first bundle RC

Set the bundle's top-level `prerelease` to `true`, then set only the chart channel metadata:

```sh
scripts/rc-candidate.sh channel --channel rc
git diff -- release-please-config.json rc-candidate.lock.json 'charts/*/Chart.yaml'
```

Commit these changes in a normal reviewed PR with a releasing conventional commit such as `fix(release): request bundle RC`. Release-please then generates the grouped RC Release PR and owns every chart version and changelog.

**Why chart annotations are required:** release-please 17.6.0's grouped commit splitter ignores root-only changes to `release-please-config.json` and `rc-candidate.lock.json`. `always-update` does not create a candidate when no package has a user-facing commit. The channel/lock annotations are tracked chart metadata that supply that release input without editing versions. The pinned-library fixture tests this behavior.

Confirm that:

- `charts/inari-server` and `charts/inari-console` have RC chart versions but stable appVersions equal to the lock;
- console `bundle.tag` and platform `agent.recommended` equal the stable lock;
- every chart has `inari.io/release-channel: "rc"` and the current candidate-lock hash;
- no component repository gained RC configuration or artifacts.

On `opened`, `reopened`, and every `synchronize`, `release-e2e.yaml` calls `e2e-candidate.yaml`, which:

- stops stale same-PR Argo runs before resolving the new head;
- reruns the resolver and fails closed on missing artifacts, moved tags, channel drift, or lock/hash mismatch;
- runs server integration at the locked stable full source commit;
- submits one immutable parameter set to Argo;
- verifies server, kubeproxy, OpenAPI, agent, and console signatures by digest;
- runs gate Ginkgo/API-schema/Playwright selections excluding quarantine, Harbor scan, and the HA path;
- posts the candidate table, Argo link, and pass/fail result to the PR.

## Subsequent bundle RCs

Land bundle/chart fixes normally. To select a newer existing stable component, let its ordinary stable chart-sync commit update appVersion, rerun the lock helper with explicit versions, and review the lock/hash diff. A lock-only correction also changes the candidate-hash annotations and therefore produces a fresh release-please update. An unchanged lock needs no new RC; rerun the existing checks instead.

Each synchronize creates a fresh candidate/result and supersedes stale same-PR GitHub and Argo runs. Never retag an RC or reuse an old digest for different content.

## Read the evidence

Every run displays and retains:

- candidate ID, reviewed lock hash, and `componentChannel: stable`;
- bundle chart source commit/package hashes, or published chart digests for schedules;
- each stable component version, source tag/full commit, and artifact digest;
- the console's exact stable server-contract version;
- source-pinned integration and tunnel results;
- Argo workflow name/UID and S3 prefix `e2e/<workflow-uid>/`.

Download `candidate.json` and `candidate.md` from Actions artifacts. In S3, `candidate.json` includes the Argo submission metadata; `manifest.txt`, `run-outcome-junit.xml`, suite JUnit, Playwright HTML/JSON/traces, fuzz replay data, scan reports, and chaos evidence are retained independently.

Nightly/weekly runs use the same reviewed lock and select only the highest published `inari-server-vX.Y.Z-rc.N` bundle tag whose appVersions and metadata match it. A newer lock without a published matching bundle RC makes the schedule fail red and non-blocking. Arbitrary-precision SemVer ordering is used; no stable bundle tag is substituted.

## Rerun

For an infrastructure flake on a Release PR, use **Re-run failed jobs** on the same run:

```sh
gh run rerun <run-id> --failed --repo 7K-Inari/inari-release-bundle
```

The PR head, lock, source commits, and digests are unchanged, so the candidate ID remains identical. For any artifact change, select a different existing stable component or land a bundle fix and review the resulting lock/metadata change instead.

Scheduled first attempts record their selected bundle tag. Later attempts download the first attempt's `rc-candidate-<run-id>-1` Actions artifact and revalidate that exact tag/SHA, OCI chart digests, lock, and component artifacts. A newer bundle RC published between attempts is not followed. If the first candidate artifact is unavailable or expired, start a new run.

## Repair failures

| Failure | Required repair |
|---|---|
| Missing lock/artifact/digest | Select another published stable component or correct the explicit lock; never use main/edge |
| Source tag SHA or artifact digest mismatch | Treat the tag as moved and select a different stable release |
| Non-stable UI/server contract | Select a console stable release with a strict stable `inariServerSpecVersion` |
| UI/runtime incompatibility | Select a compatible stable pair through the normal component release process; do not create an RC component |
| Chart appVersion/bundle.tag mismatch | Repair stable chart sync with `gh workflow run chart-sync.yml -f chart=<chart> -f version=<X.Y.Z>` |
| Channel or candidate-hash annotation mismatch | Regenerate channel/lock metadata; do not edit a release-please version |
| Signature/SBOM/provenance failure | Repair the stable artifact publisher; do not disable verification |
| Harbor scan threshold failure | Select a fixed stable component or follow the reviewed Harbor allowlist process |
| Integration/E2E test failure | Fix the owning bundle/component through its normal stable process |
| Superseded run | Review the newest PR-head candidate/result; the old run is not authoritative |
| Argo submission failure | Validate `ARGO_TOKEN`, workflow RBAC, and the candidate JSON in the Actions artifact |

## Promote the bundle RC to stable

A green RC does not promote automatically. This task/runbook never performs a stable merge.

1. Keep the selected components unchanged and set the bundle's top-level `prerelease` to `false`.
2. Run `scripts/rc-candidate.sh channel --channel stable`. This changes tracked chart channel annotations and clears the RC lock-hash annotations.
3. Commit through a normal reviewed PR with a releasing commit such as `fix(release): promote bundle RC`. Release-please proposes each chart's stable base version; do not edit those versions.
4. Review the exact stable Release PR. Stable E2E derives stable components from appVersions/recommendation, does not read the RC lock, and retains strict signature and channel checks.
5. The human merge gate and `release.yaml` remain unchanged. Stable promotion is a separate owner decision.

## Abandon and clean up

Close superseded RC PRs without deleting published evidence. Stop stale Argo runs through the PR submitter path. Keep immutable RC charts through stable promotion and the owner-approved audit window. Never move `latest` or a major/minor alias to an RC.

## Implementation handoff (2026-12-01)

Repository tests and static workflow/Argo validation do not prove a live release. No bundle RC artifact or E2E success is claimed here.

- Bundle implementation: [PR #185](https://github.com/7K-Inari/inari-release-bundle/pull/185)
- Operator documentation: [inari-docs PR #30](https://github.com/7K-Inari/inari-docs/pull/30)
- Server #236, agent #99, and UI #234 were closed unmerged because component RCs are out of scope.

The remaining live steps are human review/merge of the implementation PRs, owner validation of `RELEASE_PLEASE_TOKEN` and `ARGO_TOKEN`, creation of a real reviewed stable-component lock, and a non-stable bundle RC rehearsal. Capture the RC PR/chart URLs, lock/candidate IDs, opened and synchronize checks, Argo UID/S3 evidence, signature/scan results, scheduled rerun identity, and stale-run supersession before enabling required checks or merging any RC PR.
