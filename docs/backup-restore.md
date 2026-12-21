# Backup & Restore Runbook — Inari platform cluster

Production recovery objectives are **RPO ≤ 5 minutes** and **RTO ≤ 60 minutes**. The logical scripts in this repository support those objectives but do not prove them. Wave 6 must execute isolated PITR/WAL recovery and the complete verification hook before production sign-off.

## Scope and NATS-free tooling

| Component | Logical supplement | Production recovery requirement |
|---|---|---|
| PostgreSQL | `pg_dump` from the CNPG primary for `inari` and `openfga` | CNPG/managed HA base backups plus continuous WAL/PITR |
| Keycloak | Admin REST partial export of `inari`, including runtime Organizations/groups/clients | Restore Keycloak DB/runtime state and stable issuer; rotate bootstrap/provisioner credentials after break-glass use |
| OpenFGA | Store metadata, authorization models, every tuple page | Restore backup and prove empty-store rebuild plus the full permission matrix |
| NATS / nats-box | **Not used or accepted** | Not a v1 dependency; no JetStream backup or restore |

PostgreSQL commands execute directly in the CNPG primary. In-cluster HTTP uses a one-shot restricted Job with:

- `curlimages/curl:8.10.1@sha256:d9b4541e214bcd85196d6e92e2753ac6d0ea699f0af5741f8c6cccbfcf00ef4b`;
- no mounted Kubernetes service-account token or added RBAC;
- non-root user, RuntimeDefault seccomp, read-only root filesystem, no privilege escalation, and all capabilities dropped;
- named `secretKeyRef` credentials only, short deadlines, and cleanup after every run.

Routine backup uses the inari-realm admin client. Master/bootstrap credentials are break-glass recovery inputs only. The master provisioner remains isolated with `create-realm`; its full-admin-on-created-realms behavior is the unavoidable realm-admin-equivalent exception. `manage-realm` remains necessary for group administration and partial-export and is not a harmless permission.

## Archive format v2

`inari-backup-<UTC timestamp>.tgz` contains one safe root and:

```text
manifest.json
postgres/inari.sql
postgres/openfga.sql
keycloak/realm-inari.json
openfga/stores.json
openfga/authorization-models.json  # when a store exists
openfga/tuples.json                # all pages
```

The manifest has `formatVersion: 2` and `natsRequired: false`. Restore rejects legacy/JetStream archives, symlinks, path traversal, multiple roots, missing files, and truncated exports. Backups are sensitive: archive permissions are `0600`; tokens and secret values are never evidence fields or command arguments.

## Commands

```sh
make backup
make restore BACKUP=backups/inari-backup-<ts>.tgz
make test-recovery
```

After an externally completed and verified CNPG PITR restore, avoid overwriting it with the logical dump:

```sh
scripts/restore.sh backups/inari-backup-<ts>.tgz --skip-postgres
```

A realm delete/re-import is destructive and belongs only in the approved isolated recovery target. Restore writes every exported OpenFGA tuple in API-bounded batches.

## RPO/RTO evidence hooks

A plain fresh-kind run is only a **logical restore check**:

```sh
make dr-drill BACKUP=backups/inari-backup-<ts>.tgz
```

It ends with `LOGICAL RESTORE PASSED — RPO/RTO NOT PROVEN`. It is not PITR evidence and is never a substitute for the production gate.

For the coordinated Wave 6 full recovery, supply:

- `DR_INCIDENT_EPOCH`: incident declaration time;
- `DR_PITR_TARGET_EPOCH`: selected PITR target;
- `DR_SENTINEL_EPOCH` and `DR_SENTINEL_RECOVERED=true`: recovered timestamped sentinel;
- `DR_WAL_ARCHIVE_EPOCH`: verified WAL/archive position;
- `DR_VERIFY_HOOK`: executable called after base verification for empty-store OpenFGA rebuild, full allow/deny matrix, outbox replay, canonical smoke, and agent reconnect;
- `--evidence-dir`: sanitized output directory;
- `--require-full-recovery`.

RPO is `incident - recoveredSentinel` and must be **0–300 seconds**. RTO is `verificationComplete - incident` and must be **0–3600 seconds**. Missing values are not zero and are not a pass. The RTO clock stops only after every hook check succeeds. `evidence.json` uses `inari.dr-evidence/v1` and records the mode, measurements, limits, per-check status, and `natsRequired: false`.

## Offline checks

```sh
bash -n scripts/*.sh scripts/lib/*.sh
shellcheck -S warning scripts/*.sh scripts/lib/*.sh
scripts/test-recovery.sh
```

The offline suite covers legacy archive rejection, unsafe roots, RPO 300/301/future cases, missing full-recovery evidence, executable NATS references, and restricted Job fields. It does not create a cluster or execute live DR.

## Audit, retention, and secrets

Audit is application-level append-only, with operator-owned hot/archive retention. PostgreSQL superusers can alter rows; no WORM or immutable-compliance claim is made. Outbox replay retention is separate from the five-minute RPO and starts at 720 hours (30 days), with an explicit required production value.

Notification webhook HMAC secrets use per-row envelope encryption and AAD binding. They are write-only (`json:"-"`), never stored as plaintext, and fail closed on a missing/wrong KEK or tampered ciphertext. Old backups containing plaintext remain sensitive; recreate and rotate rather than enabling a plaintext compatibility read.
