# Backup & Restore Runbook — Inari platform cluster

Covers the M0 backup/restore scope (plan §9 M0, §12.1/1): PostgreSQL, Keycloak
config, OpenFGA store and NATS JetStream. A **tested restore** is an M0 exit
criterion — the DR drill below is that test.

## Scope & strategy

| Component | What is backed up | How | Restore mechanism |
|---|---|---|---|
| PostgreSQL (CNPG) | logical dumps of `inari` + `openfga` databases | `pg_dump --clean --if-exists` from the CNPG primary pod | `psql -f` into the same databases |
| Keycloak | full realm `inari` representation (clients, groups, roles, orgs) | admin REST `partial-export` | delete realm + re-import via admin REST |
| OpenFGA | store, authorization model, tuples | OpenFGA HTTP API | recreate store, write model, write tuples |
| NATS | all JetStream streams | `nats stream backup` (via nats-box pod) | `nats stream restore` |

Logical dumps are chosen for M0 because they restore into *any* Postgres,
which is what makes fresh-cluster DR simple. Post-M0 hardening: CNPG
continuous backup (barman) to object storage for point-in-time recovery —
noted in the chart values as a future extension.

## Archive format

`inari-backup-<UTC timestamp>.tgz`:

```
inari-backup-<ts>/
  manifest.json                      # createdAt, chart version, counts
  postgres/inari.sql                 # logical dump, --clean --if-exists
  postgres/openfga.sql
  keycloak/realm-inari.json          # realm representation
  openfga/stores.json                # may be empty pre-control-plane
  openfga/authorization-models.json  # only if a store existed
  openfga/tuples.json                # only if a store existed
  nats/streams.json                  # stream inventory
  nats/jetstream-backup.tgz          # only if streams existed
```

Empty-component backups are valid: before inari-server exists, OpenFGA has no
store and NATS has no streams; the scripts warn and continue.

## Prerequisites

- `kubectl` context pointing at the platform cluster; `jq`, `tar`, `helm` locally.
- The `nats-box` deployment running in the namespace (enabled by default in
  the composed stack) — all in-cluster HTTP/CLI work runs from it.
- Admin password available in secret `inari-db` (chart-managed).

## Procedures

### Take a backup

```sh
make backup                       # writes ./backups/inari-backup-<ts>.tgz
# or
BACKUP_DIR=/mnt/backups scripts/backup.sh /mnt/backups
```

Verify the archive: `tar tzf backups/inari-backup-<ts>.tgz` and check
`manifest.json`.

### Restore onto an existing stack

The target must have the gitops stack (gitops/ Applications) installed and healthy. Logical dumps
are idempotent (`--clean`), so restoring onto a used stack is supported.

```sh
make restore BACKUP=backups/inari-backup-<ts>.tgz
```

### DR drill (M0 exit gate)

Provisions a **fresh** kind cluster, installs the chart, restores the backup
and runs the full smoke verification (workloads, databases, realm, OpenFGA,
JetStream):

```sh
make dr-drill BACKUP=backups/inari-backup-<ts>.tgz
# keep the DR cluster for inspection:
scripts/dr-drill.sh backups/inari-backup-<ts>.tgz --keep
```

Exit code 0 + `DR DRILL PASSED` = restore verified. The DR cluster is deleted
unless `--keep` is passed.

## RPO/RTO notes

- **RPO** = backup cadence (manual for M0; schedule via CI/cron in your
  environment). PITR arrives with CNPG barman (post-M0).
- **RTO** ≈ fresh kind cluster + chart install + restore + verify: the drill
  measures it end-to-end.

## Failure playbook

- `no CNPG primary pod found` — cluster mid-failover; retry once the CNPG
  `Cluster` reports healthy.
- `could not obtain Keycloak admin token` — Keycloak not fully up, or the
  operator-generated `keycloak-initial-admin` bootstrap secret was rotated or
  deleted out of band.
- OpenFGA/NATS steps skip with a warning when the backup has no data for them;
  that is expected for pre-control-plane backups.

## Persistent e2e CNPG physical recovery (implementation-only until Wave 5)

The legacy procedures above are logical, kind-based M0 drills. The persistent
**inari-e2e** environment instead uses the CNPG Barman Cloud plugin and a
semaphore-coordinated Argo WorkflowTemplate in
`inari-tests/gitops/e2e/argo-workflows/workflowtemplate-e2e-nightly-reset.yaml`. The two
mechanisms have different evidence contracts; a logical-drill result is not a
CNPG physical-restore result.

### Owner prerequisites and scope

Before any later manual proof, an owner must create a dedicated Garage bucket
and a key with read/write on only that bucket (`owner=false`), then store its
access key ID and secret access key in Vault `inari-e2e/cnpg-backup`. The ESO
projection contains no plaintext in Git and does not reuse the Argo artifact
credential. The reset CronWorkflow and ScheduledBackup remain suspended; the
ScheduledBackup also has `immediate: false`.

The recovery-only e2e overlay requires the **existing** healthy
`Cluster/postgresql`. It must not be used to initialize an empty namespace. A
new namespace needs a separate reviewed day-0 revision that performs initdb,
enables initial archiving, creates a valid current Backup, and only then adopts
this overlay. No such fallback is implicit in the workflow.

### Reconciliation and failure safety

`automated.selfHeal: true` is unchanged before, during, and after reset. Git
renders only `bootstrap.recovery.backup.name=e2e-nightly-reset-current` and no
creation-time plugins. After UID-preconditioned source deletion ArgoCD, not the
driver, creates the new-UID/new-PVC recovery. The driver never patches an Application
or bootstrap and applies only `/spec/plugins` as `e2e-nightly-reset`.

Writers are isolated before the marker and fresh Backup, so normal WAL replay
cannot absorb later application writes. Static Git does not invent a
`targetImmediate` backup ID. Archiving resumes only after direct marker/realm/
OpenFGA store-row and Chainsaw content proof, with a new server name and without
`cnpg.io/skipEmptyWalArchiveCheck`.

A pre-deletion failure restores captured plugins and releases quiesce with the
old data intact. A post-deletion failure does not fabricate old-PVC rollback or
initdb: ArgoCD continues the same recovery while applications remain quiesced
and plugins remain absent. Retain the current Backup and evidence and use a
reviewed verification/resume. A normal new nightly must not claim it can take a
fresh backup from the deleted source. Outside reset, ordinary drift self-heals;
only reset-owned plugin drift is deferred. An out-of-band deletion recovers
from the last current Backup with plugins absent and scheduled backups fail
closed until resume.

### Manual proof and evidence gate (later, not executed here)

After merge, owner prerequisites, GitOps convergence, and three healthy source
instances, a reviewer may submit with a full source SHA:

```sh
argo submit --from workflowtemplate/e2e-nightly-reset -n inari-e2e \
  -p charts-ref=<full-merged-or-candidate-source-SHA> \
  -p confirmation=RESET-INARI-E2E --wait
```

Require a newly completed current Backup UID/backup ID after the marker;
ArgoCD-created recovery with no initdb or creation plugins; exact
marker/realm/OpenFGA assertions before reseed; three healthy instances; stable
`postgresql-rw`/`-ro`/`-r` DNS; DR plus ordinary API/UI smoke; cleanup; redaction;
timings; and semaphore evidence under `e2e/<uid>/reset/`. Verify
`automated.selfHeal: true` throughout and a new backup server name only after
proof. This reset does **not** claim a physical NATS restore.

Only a reviewed green manual proof permits a separate schedule-enablement PR.
A later genuinely scheduled green reset is required before the reset counts as
a chaos-activation gate. Implementation, manual proof alone, or a green wrapper
without every leg is never scheduled evidence.
