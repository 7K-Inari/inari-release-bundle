# Stable and release-candidate flow

This repository uses release-please manifest mode for two channels. The existing human merge gate is unchanged: `release-please.yml` only proposes a grouped Release PR; `release.yaml` is the sole post-merge detector and OCI chart publisher.

| Channel | Version | Publication | Bundle E2E selection |
|---|---|---|---|
| Edge | `<pending>-<shortsha>` plus moving `edge` | Existing per-main chart publication | Never an E2E input |
| RC | `X.Y.Z-rc.N`, N starts at 1 | Immutable GitHub prerelease and exact OCI chart versions | Reviewed `rc-candidate.lock.json` |
| Stable | `X.Y.Z` | Existing stable chart publication | Explicit stable Release PR mode only |

All packages use `versioning: prerelease` and `prerelease-type: rc.1`. `prerelease: false` is the stable default. During an RC window, change only `prerelease` to `true`; release-please generates `rc.1`, then `rc.2`, and so on. Setting it back to `false` proposes the stable base version through the normal stable Release PR. Never hand-edit chart versions, generated manifests, or changelogs.

## Prerequisites and owner actions

1. Configure `RELEASE_PLEASE_TOKEN` in every component and this repository. It must create/update Release PRs and dispatch chart sync. The existing PAT/GitHub App credential is sufficient; a second release detector or new app is not required. `GITHUB_TOKEN`-created PR events are not a valid proof that checks will run.
2. Configure `ARGO_TOKEN` here as the **full** `Bearer …` value for the namespace-scoped `e2e-submitter` ServiceAccount.
3. After the first real green RC run, add its final candidate and server-integration check contexts to branch protection. Context names must be copied from that run, not guessed.
4. Apply the Argo WorkflowTemplate/RBAC changes before opening the first bundle RC PR. The submitter needs workflow patch/update only to stop stale same-PR runs.
5. Delete the retired Actions evidence-service secret and Vault entry after the merged manifests are applied. Any externally hosted evidence service is owned and decommissioned separately; this repository no longer needs credentials for it.

## Create the first RC

Component RC artifacts must exist before the bundle lock can resolve. Enable bundle RC mode **before** component chart-sync dispatches arrive so chart/appVersion channels cannot mix.

1. **Server:** open a normal PR that sets `prerelease: true` and includes a releasing conventional commit. Review the release-please-generated `X.Y.Z-rc.1` Release PR. When authorized, merge that non-stable RC PR. Confirm `release.yml` publishes signed server, kubeproxy, and OpenAPI artifacts and a `release-artifacts-<version>` digest manifest.
2. **Agent:** repeat the RC request. Confirm the signed `vX.Y.Z-rc.N` image, exact unprefixed Helm chart, and digest manifest exist.
3. **Console:** pin the exact server RC contract and commit generated files:

   ```sh
   cd inari-ui
   npm run sync:api -- X.Y.Z-rc.N
   npm ci
   npm run codegen
   git diff --check
   ```

   Set UI `prerelease: true` in a normal PR, then review/merge the non-stable UI RC Release PR when authorized. Its contract gate requires an RC server pin; stable UI still requires stable server OpenAPI.

4. **Bundle:** set `prerelease: true` in a normal PR. Component publishers dispatch `appversion-bump`; `chart-sync.yml` updates chart `appVersion` and console `bundle.tag` with the same strict RC versions.
5. Authenticate to GHCR and generate a lock from **explicitly selected** published RC versions (examples only; use the versions actually released):

   ```sh
   cd inari-release-bundle
   oras login ghcr.io
   scripts/rc-candidate.sh lock \
     --server 4.2.0-rc.1 \
     --agent 0.7.0-rc.1 \
     --console 2.8.0-rc.1 \
     --output rc-candidate.lock.json
   jq . rc-candidate.lock.json
   ```

   The helper resolves every source tag to a full commit and every artifact tag to a digest. It never chooses latest, stable, edge, or a moving RC channel. Review the lock through a normal PR; do not hand-edit the release-please branch.

6. Confirm `charts/inari-server` and `charts/inari-console` have RC chart versions, their appVersions equal the lock, and console `bundle.tag` equals the selected console RC. The console source commit's `package.json.inariServerSpecVersion` must equal the selected server RC.
7. The grouped bundle release-please PR proposes RC charts. On `opened`, `reopened`, and every `synchronize`, `release-e2e.yaml` calls `e2e-candidate.yaml`, which:

   - reruns the resolver and fails closed on any mismatch;
   - runs server integration at the locked full source commit;
   - submits one immutable parameter set to Argo;
   - verifies server, kubeproxy, OpenAPI, agent, and console signatures by digest;
   - runs the gate Ginkgo/API-schema/Playwright selections excluding quarantine, Harbor scan, and HA path;
   - posts the candidate table, Argo link, and pass/fail result to the PR.

## Subsequent RCs

Land fixes in the affected component and merge its newly proposed `rc.N+1` Release PR. Run the lock helper with the new explicit versions and review the lock diff. Chart-sync and release-please update the same bundle Release PR lineage. Each synchronize produces a fresh candidate/result and supersedes stale same-PR GitHub and Argo runs. Never retag an existing RC or reuse an old digest for a new artifact.

## Read the evidence

Every run displays and retains:

- candidate ID and lock hash (the ID excludes run-attempt metadata);
- bundle chart source commit/package hashes, or published chart digests for schedules;
- each component version, source tag/full commit, and artifact digest;
- the console/server OpenAPI contract version;
- source-pinned integration and tunnel results;
- Argo workflow name/UID and S3 prefix `e2e/<workflow-uid>/`.

Download `candidate.json` and `candidate.md` from the Actions artifacts. In S3, `candidate.json`, `manifest.txt`, `run-outcome-junit.xml`, suite JUnit, Playwright HTML/JSON/traces, fuzz replay data, scan reports, and chaos evidence are retained independently of the external analytics backend.

Nightly/weekly runs use the same reviewed lock and select only the highest published `inari-server-vX.Y.Z-rc.N` bundle tag whose appVersions match it. A newer lock without a published matching bundle RC makes the schedule fail red and non-blocking; stable is never substituted.

## Rerun

For an infrastructure flake on a Release PR, use **Re-run failed jobs** on the same run. The PR head, lock, source commits, and digests are unchanged, so the candidate ID remains identical:

```sh
gh run rerun <run-id> --failed --repo 7K-Inari/inari-release-bundle
```

For any artifact or contract change, push a new component RC and reviewed lock instead. Do not use rerun to follow newer artifacts. For schedules, start a new run if the lock changed; same-lock reruns resolve the same published bundle RC.

## Repair failures

| Failure | Required repair |
|---|---|
| Missing lock/artifact/digest | Publish the selected component RC or correct the explicit lock; never select stable as a fallback |
| Source tag SHA or artifact digest mismatch | Treat the tag as moved. Rebuild/publish a new RC and update the lock |
| UI/server contract mismatch | Run `npm run sync:api -- <selected-server-rc>` in UI and publish a new console RC |
| Chart appVersion/bundle.tag mismatch | Repair chart sync with `gh workflow run chart-sync.yml -f chart=<chart> -f version=<exact-version>` |
| Signature/SBOM/provenance failure | Fix the component publisher; do not disable cosign or use edge artifacts |
| Harbor scan threshold failure | Patch and publish a new RC, or use the reviewed Harbor allowlist process |
| Integration/E2E test failure | Land a fix in the owning component and produce the next RC |
| Superseded run | Review the newest PR-head candidate/result; the old run is not authoritative |
| Argo submission failure | Validate `ARGO_TOKEN`, workflow RBAC, and the candidate JSON in the Actions artifact |

## Promote to stable (separate deliberate cycle)

A green RC does not automatically promote. This task/runbook never performs a stable merge.

1. Set `prerelease: false` in server and agent and use their normal stable release-please/human gates.
2. After stable server OpenAPI is published, re-pin UI to that stable server version, set UI `prerelease: false`, and use the stable UI gate. Stable UI rejects RC/edge/main pins.
3. Let stable chart-sync update the bundle, set bundle `prerelease: false`, and review the exact stable Release PR.
4. Stable Release E2E remains an explicit strict mode and does not consume the RC lock.

## Abandon and clean up

Close superseded RC PRs without deleting published evidence. Stop stale Argo runs through the PR submitter path. Keep immutable RC tags/artifacts through stable promotion and the owner-approved audit window; automatic deletion is out of scope. Never move `latest` or a major/minor alias to an RC.

## Live rehearsal handoff (2026-12-01)

Repository tests and static workflow/Argo validation do not prove a live release. No RC artifact or E2E success is claimed here. Implementation PRs are open separately:

- [Bundle #185](https://github.com/7K-Inari/inari-release-bundle/pull/185)
- [Server #236](https://github.com/7K-Inari/inari-server/pull/236)
- [Agent #99](https://github.com/7K-Inari/inari-agent/pull/99)
- [UI #234](https://github.com/7K-Inari/inari-ui/pull/234)
- [Docs #30](https://github.com/7K-Inari/inari-docs/pull/30)

The first unexecuted live step is human review/merge of those implementation PRs. An owner must then configure/validate `RELEASE_PLEASE_TOKEN` and `ARGO_TOKEN` before enabling the server RC window as described above. Capture real RC PR/artifact URLs, the generated lock/candidate ID, opened and synchronize check runs, Argo UID/S3 evidence, and stale-run supersession before enabling required checks or merging any RC PR.
