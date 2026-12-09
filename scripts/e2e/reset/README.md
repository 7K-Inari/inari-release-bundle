# Nightly CNPG reset driver and DR evidence

`reset/` is a stdlib-only Go driver for the persistent **inari-e2e** recovery
drill. It is source code and offline tests only until a separately reviewed
manual restore proof. The CronWorkflow and ScheduledBackup remain
`suspend: true`; no implementation result is restore or scheduled evidence.

## Ownership and safe creation

- `gitops/e2e/env/platform-config.yaml` keeps `automated.selfHeal: true` in
  every state and renders **only**
  `bootstrap.recovery.backup.name=e2e-nightly-reset-current`. It never renders
  initdb or creation-time plugins.
- The e2e overlay assumes an **existing** healthy `Cluster/postgresql`. An empty
  namespace cannot satisfy the current Backup reference. A new namespace needs
  a separate reviewed day-0 revision: initdb, initial archiving, a valid
  current Backup, then adoption of the recovery-only overlay. There is no
  implicit initdb fallback in this driver.
- The driver never creates a Cluster and never patches an Application or
  bootstrap. After exact source deletion, ArgoCD self-heals a new-UID/new-PVC
  recovery from Git with no plugins.
- Only `/spec/plugins` is applied with SSA field manager `e2e-nightly-reset`.
  ArgoCD ignores only fields owned by that manager and continues to reconcile
  bootstrap and every ordinary field.
- Static Git does not use `targetImmediate`: its required backup ID is
  run-specific. Normal WAL replay is bounded by isolating application writers
  before marker commit and keeping them isolated until direct content proof.

## Fixed name, fresh identity

`Backup/e2e-nightly-reset-current` is a stable Git reference, not permission to
reuse stale content. Every run:

1. isolates inari-server, OpenFGA, and Keycloak with run-scoped NetworkPolicies;
2. commits a unique row in `public.e2e_nightly_reset_markers` containing run ID,
   random nonce, source Cluster UID, and commit timestamp;
3. archives the previous Backup identity, deletes only that exact Backup CR UID
   (not object-store data), waits for deletion, then creates a new current Backup;
4. requires a new UID, `completed` phase, non-empty backup ID and timestamps,
   marker-before-backup ordering, `method=plugin`, `target=primary`, and the
   current source cluster/server name;
5. rechecks that identity immediately before deleting the source Cluster.

Pending, failed, stale, reused, wrong-source, wrong-method, missing-field, or
timestamp-inconsistent Backups never authorize deletion.

## Ordered lifecycle

```text
validate synced Git/source/selfHeal/consent
  -> quiesce application writers
  -> commit marker
  -> ensure source archiving
  -> create and validate fresh current Backup
  -> disable plugins
  -> delete only the validated source Cluster and old PVC UIDs
  -> ArgoCD creates recovery-only/plugin-free Cluster
  -> wait for three healthy instances and stable postgresql-rw/-ro/-r DNS
  -> exact marker + Keycloak realm + OpenFGA store-row assertions while isolated
  -> remove quiesce and recycle clients
  -> Chainsaw dr/restored-content (including OpenFGA API, before reseed)
  -> re-enable plugin with a new serverName
  -> idempotent seed
  -> Chainsaw bootstrap + Ginkgo smoke + Playwright @smoke
  -> cleanup and evidence
```

`cnpg.io/skipEmptyWalArchiveCheck` is forbidden. A recovered Cluster never
archives into the source WAL archive; post-proof archiving uses a different
run-scoped server name.

## Failure and resume behavior

- **Before source deletion:** restore captured plugins, remove quiesce, and
  leave the old Cluster/data intact. A bounded cleanup context still performs
  this rollback after SIGTERM cancels the operation. Backup CR replacement never
  deletes source PVCs or physical objects. If a failed current CR exists,
  repair/retry it before relying on automatic recovery; there is no initdb fallback.
- **After source deletion:** do not claim old-PVC rollback. ArgoCD continues
  the same recovery-only Git creation even if the driver crashes. Applications
  stay quiesced and plugins stay absent pending reviewed verification/resume.
  Do not run a normal new nightly and pretend a fresh source Backup is possible.
- **Stalled recovery or marker mismatch:** remain quarantined with the current
  Backup and diagnostics retained. A reviewed resume may wait for the same
  recovery, rerun direct/DR assertions, and only then re-enable archiving.
- **After content proof:** service/seed/smoke failures may receive best-effort
  service restoration, but the run remains red and earns no gate.
- **Outside reset:** bootstrap and ordinary-field drift self-heal to Git. Only
  reset-owned plugin drift is ignored. An out-of-band Cluster deletion recovers
  from the last current Backup with plugins absent; scheduled backups fail
  closed until verification/resume re-enables archiving.

## Secret and RBAC boundary

The reset ServiceAccount has no Secret access. Garage credentials arrive only
through `ExternalSecret/cnpg-backup-garage` from Vault
`inari-e2e/cnpg-backup`; the ObjectStore contains references. The backup key is
limited to its CNPG bucket and is unrelated to the Argo artifact credential.
The driver has namespaced, exact-name Cluster/Backup/PVC permissions and only
read access to the platform Application for the `selfHeal: true` assertion. It
has no ClusterRole, Application mutation, or Secret permissions.

## Evidence

Under `e2e/<workflow-uid>/reset/` the WorkflowTemplate stores:

- `source.json`, driver report/JUnit, `timings.json`, and `state.json`;
- sanitized Backup/restore identity and non-secret `dr-values.yaml`;
- Chainsaw DR, bootstrap, Ginkgo, and Playwright JUnit/report artifacts;
- re-enable evidence, run-outcome JUnit, manifest, Argo workflow JSON, and
  `semaphore.json` with the lock and workflow state;
- Argo archived logs. Credentials are never included in state or evidence.

The driver captures raw Kubernetes object output for parsing instead of echoing
it into archived logs; only sanitized phase summaries and redacted errors are
reported. Smoke legs use the existing `e2e-runner` identity rather than
inheriting the destructive reset ServiceAccount.

A red, missing, or omitted leg is not a restore proof.

## Offline tests

From this directory:

```sh
go test ./...
go test -race ./...
go vet ./...
```

The tests use injected operations and fake `kubectl`/`psql`/`curl` responses.
They cover unsafe input, fresh-backup negatives, pre-/post-deletion behavior,
plugin-only SSA, Backup revalidation, ESO readiness, redaction/JUnit/timings,
and execution of the actual Chainsaw DR shell blocks. No cluster is contacted.

## Later reviewed manual proof (not run by this child)

After merge and owner provisioning of the dedicated Garage bucket/key and
Vault item, wait for GitOps convergence, a ready ExternalSecret/ObjectStore, a
free environment lock, and three healthy existing source instances. Then a
reviewer may submit the template with an exact full source SHA:

```sh
argo submit --from workflowtemplate/e2e-nightly-reset -n inari-e2e \
  -p charts-ref=<full-merged-or-candidate-source-SHA> \
  -p confirmation=RESET-INARI-E2E --wait
```

Record Argo UID and S3 prefix. Require a new completed Backup identity,
ArgoCD-created new Cluster/PVCs with no initdb or creation plugins, exact
marker/realm/OpenFGA content before reseed, three Ready instances, stable DNS,
DR plus ordinary API/UI smoke, timings, cleanup, redaction, and semaphore
proof. `automated.selfHeal: true` must be unchanged before/during/after. Only a
reviewed green manual result permits a separate schedule-enablement PR; a later
scheduled green reset is required before the reset counts as a chaos gate.
