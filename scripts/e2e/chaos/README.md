# M1W9 LitmusChaos weekly experiments

Five bounded resilience scenarios run inside the existing `e2e-stack` weekly workflow. They use the existing `e2e-env-lock` semaphore, existing persona/artifact secrets, and S3 evidence path. There is no ChaosCenter, Grafana, public route, new credential, or PR/release gate.

## Ownership and pins

- **Install:** `7k-app-of-apps/apps/7kgroup/litmuschaos.yaml`, official `litmus-core` chart **3.31.1**, operator/runner **3.31.0**, `operatorMode=namespaced`, destination `inari-e2e`. The GitOps acceptance checks all three CRDs Established and confirms no chart ClusterRole/Binding.
- **Tests:** this directory and `gitops/e2e/argo-workflows/`. Vendored fault definitions come from official `chaos-charts` tag **3.31.0**. The network helper is pinned to `gaiadocker/iproute2@sha256:d0cd5819fbeaf2e7501dcb223bb5bad4fda7c1e76ff9877baba6e559c70b6d1e`.
- **Container runtime:** network faults use RKE2's CRI v1 socket at `/run/k3s/containerd/containerd.sock`, in both the experiment defaults and engine overrides. The generic `/run/containerd/containerd.sock` endpoint on these nodes does not register `runtime.v1.RuntimeService`; the install chart has no socket values knob.
- **Isolation:** the driver requires exactly namespace `inari-e2e`, domain `inari-e2e.7kgroup.org`, and Keycloak `https://auth-e2e.7kgroup.org`. It resolves exact Ready pod names and renders both `spec.selectors.pods` and `TARGET_PODS`. A separate evidence snapshot records each pod's name, UID, node, and target container. `nats-outage` refuses injection unless its three Ready targets cover `k8s-worker-1`, `k8s-worker-2`, and `k8s-worker-3` exactly once. `chaos-rbac.yaml` contains namespaced Roles only and no Secret access.

## Prerequisites

1. The GitOps Litmus Application is Healthy, its three APIs are served, and deployment `litmus` has one Ready replica.
2. The e2e CNPG cluster has **three healthy instances** before `cnpg-primary-delete`; the driver refuses any other topology.
3. Server replacement and the negative control require `ha=true` and exactly two Ready server replicas.
4. The normal workflow `env-prep` and `seed` have completed. A red baseline `@smoke` prevents injection.
5. k6 must be green in `weekly-suite=all`. `weekly-suite=chaos` deliberately skips k6 for focused manual acceptance.

## Scenarios

Faults have a bounded 120-second native observation window. Scenarios are sequential; a failed leg prevents later injection. `server-pod-delete` uses a one-second Litmus duration and a 120-second post-delete interval: the pinned 3.31.0 implementation deletes exactly one snapshotted pod, then retains continuous probes and the during-fault Playwright gate for the observation window. A zero duration would skip injection entirely.

| `chaos-scenario` | Fault and exact target | Independent proof |
|---|---|---|
| `cnpg-primary-delete` | Graceful pod-delete of the current CNPG primary | Three-instance preflight; primary changes; all three instances return Ready; a run-owned tenant survives in SQL and through the API |
| `keycloak-latency` | 250 ms server → `keycloak-service.inari-e2e.svc.cluster.local` | Native Keycloak discovery + API 401 probes, gate Playwright selection, recovery smoke |
| `nats-outage` | 100% packet loss on all three NATS pods | Tenant creation is accepted during the outage; at least one unpublished outbox row for that returned `org_id` accumulates; that org drains with no dead-letter and becomes readable after recovery |
| `openfga-latency` | First 250 ms, then 90 seconds server → `openfga.inari-e2e.svc.cluster.local` | Gate Playwright in window one; a fresh run-owned tenant/token in window two must produce 403/5xx or the bounded 75s deadline, never 2xx or stale-token 401; protected read recovers |
| `server-pod-delete` | Graceful delete of exactly one of two server pods | API 401 native probe, gate Playwright, two updated Ready replicas, scenario-org outbox drain, tenant read, recovery smoke |
| `negative-control` | **Manual only:** 100% packet loss on both server pods | Native API probe, direct API check, and Playwright must all observe failure; the Argo leg then fails intentionally after cleanup and recovery |

For the normal gate selection the driver runs Playwright `--grep "@p0|@smoke" --grep-invert @quarantine`. Baseline, NATS, and recovery use `@smoke`. The opt-in `reporter.mjs` marks the first non-setup test; only then does the driver apply the engine. Normal Playwright runs do not load this reporter.

## Manual acceptance

Select each scenario through the RC-resolving weekly caller and require `Succeeded` for the five positive scenarios:

```sh
gh workflow run e2e-weekly.yaml --repo 7K-Inari/inari-release-bundle \
  -f weekly-suite=chaos -f chaos-scenario=<scenario>
```

Run the negative control only by direct expert submission with a complete immutable candidate. **Expected:** the workflow ends `Failed`, `chaos.negative-control` is retained as failed JUnit, and its cleanup/domain-recovery/Playwright-recovery checks are green. If the outage does not break all three required probes, the wrapper says the control was ineffective; that is not validation.

The whole workflow holds `e2e-env-lock` from `resolve` through chaos cleanup and `onExit`. A contending workflow therefore remains pending while a fault is active. Do not run a second chaos submission to “speed up” acceptance.

The chaos init container clones the candidate's exact `charts-ref` and builds the driver from that commit. A fix merged after an RC cannot be validated by that older RC; select only a reviewed immutable candidate whose bundle source SHA contains the change under test. Never substitute a main, edge, PR, or inline-driver source for acceptance.

## JUnit and evidence

Each leg writes:

- `e2e/<workflow-uid>/chaos/<scenario>/junit.xml` — testsuite `chaos.<scenario>`;
- `e2e/<workflow-uid>/chaos/<scenario>/evidence/` — rendered engines/experiments, exact target snapshots, distinct running/terminal ChaosResult JSON, live engine JSON, sanitized helper status, runner/helper logs, domain-probe JSON, driver report, and raw Playwright JUnit/HTML/results.

Target evidence uses `target-<engine>.json`: the legacy `pods` array remains a sorted name list, while `targets` contains `{pod,uid,node,container}` objects. `results/<engine>-running.json` retains the snapshot that released during-fault checks and `results/<engine>.json` is terminal. If injection reaches a terminal error first, the driver retains the latest partial Running snapshot separately and still emits lifecycle and helper-coverage failures. `lifecycle-<engine>.json` records each target's `injected`, `reverted`, and derived `state`. `helpers/<engine>.json` maps actual helpers to targets/nodes and records phase/conditions, container image/imageID/state and waiting/terminated details, allowlisted target/runtime/socket values, and the mounted socket hostPath; arbitrary environment values, secret references, and Secrets are not collected. Evidence read/write failures are explicit driver failures.

For network faults, a start-of-test Running phase is not injection. Every target must be `injected` in the running snapshot and `reverted` in terminal annotations or `status.history.targets`. Derived states distinguish `not-injected`, `injection-error`, `revert-error`, and `complete`; missing, duplicate, conflicting, unknown, or unexpected targets fail closed. Positive scenarios require native Completed/Pass and 100%; the manual negative control retains its intentional native failure semantics but still requires complete per-target injection/revert.

JUnit testcases independently cover baseline, native phase/verdict, each target's lifecycle, helper coverage, native `probeSuccessPercentage`, browser checks, scenario invariants, cleanup/leak checks, target identity/readiness after recovery, and domain/browser recovery. The score testcase is named `resilience score = <value>%` (prefixed by engine where needed). It is the unchanged Litmus score, not a weighted score. A native 100% cannot hide a failed target or independent check.

The existing `onExit` handler archives all optional chaos wrappers, raw Playwright XML, candidate JSON, and a run manifest to S3, including failed/aborted runs.

## Cleanup and break-glass

Normal cleanup patches each engine to `engineState=stop`, archives results, and deletes only exact run-scoped engine/result/experiment names plus runner/experiment resources recorded in engine status. No broad-label delete is used. A post-run list checks for leftovers.

If the driver pod is lost, the 120-second native duration is the backstop. After identifying the run and confirming namespace `inari-e2e`, use the recorded manifest/evidence names for a bounded stop/delete; never copy these commands against another namespace or substitute a live engine name:

```sh
kubectl -n inari-e2e get chaosengines,chaosresults,pods,jobs \
  -l e2e.inari.io/run-id=<workflow-uid>
kubectl -n inari-e2e patch chaosengine <exact-engine> \
  --type=merge -p '{"spec":{"engineState":"stop"}}'
kubectl -n inari-e2e delete chaosengine <exact-engine> --wait=true --timeout=45s
kubectl -n inari-e2e delete chaosresult <exact-result> --ignore-not-found
kubectl -n inari-e2e delete chaosexperiment <exact-experiment> --ignore-not-found
```

Then run an ordinary `mode=smoke` workflow before further chaos. GitOps installation/topology changes never use direct `kubectl apply`; the commands above are fault cleanup only.

## Activation gates — currently not live

`.github/workflows/e2e-weekly.yaml` defaults to `weekly-suite: load`. Change the scheduled default to `all` in a separate activation PR only after **both**:

1. the fuzz-stability successor is merged, at least three consecutive scheduled nightlies are green across env-prep, Ginkgo, Playwright, and fuzz, and the latest scheduled weekly k6 run is green;
2. `e2e-nightly-reset` is enabled and has a successful semaphore-coordinated restore proof.

The reset remains suspended pending its reviewed manual and scheduled restore proofs, so this implementation does **not** claim a live chaos schedule. Activation preserves Saturday 02:17 UTC, the non-cancelling GitHub concurrency group, Argo semaphore, and Sunday 01:17 reset spacing. Observe the first scheduled load+chaos run green before calling activation complete. Chaos remains non-gating forever.

## Static tests

```sh
cd scripts/e2e/chaos
go test ./...
node --test reporter.test.mjs
```

CI runs both. The tests cover environment/manifest guards, all engine rendering and pins, native result parsing, JUnit independence, exact-name cleanup, protected-read classification, workflow selection, and the load-only schedule.
