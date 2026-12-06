# Direct Delivery Migration

## Contract

`Queue.Dispatch` sends an ordinary job using its application `Job.Type` and exact `Job.PayloadBytes()`. Correlation travels beside the job through versioned driver metadata:

```json
{
  "schema_version": 1,
  "dispatch_id": "dsp_...",
  "job_id": "job_...",
  "queue": "critical"
}
```

Drivers carry the record using their native transport boundary:

- Sync and Workerpool retain it privately on the in-memory `Job` value.
- Redis stores JSON in the `goforj-queue-driver-job-metadata` Asynq header.
- NATS, SQS, and RabbitMQ add an optional `metadata` member to their existing transport message.
- SQL stores JSON in the nullable `queue_jobs.metadata_json` column.

Missing metadata is valid for legacy and low-level deliveries. Version 1 is trusted. Malformed or unknown versions never block application delivery and never supply correlation IDs; workers fall back to the physical application identity.

Application jobs queued through the retired `bus` package may still use the legacy `bus:job` envelope during the ordinary direct-delivery rollout. This compatibility path does not include the removed chain, batch, callback, or continuation protocols.

## Deployment order

Queue v0.4.1 supports direct delivery, the legacy `bus:job` format, and SQL claim fencing. For upgrades from v0.4.1, use the cutover below. Use these rollout steps when switching from an older release that understands only `bus:job`.

Compatibility is intentionally one-way: a new worker reads old envelopes and new direct deliveries, while an old worker does not understand a new application-type delivery. Use this expand-and-contract rollout:

1. Prepare SQL deployments without overlapping worker versions. New SQL workers fence every processing claim with `processing_token`, but old workers settle by row ID and cannot honor that generation fence. Quiesce every old SQL worker before starting any new SQL worker, even while producers still use `queue.WithLegacyDirectEnvelope()`.

   For externally managed schemas, add both nullable columns while the old SQL worker fleet is quiesced:

   | Dialect | `metadata_json` | `processing_token` |
   | --- | --- | --- |
   | PostgreSQL | `TEXT NULL` | `TEXT NULL` |
   | SQLite | `TEXT NULL` | `TEXT NULL` |
   | MySQL | `TEXT NULL` | `VARCHAR(64) NULL` |

   For example, PostgreSQL and SQLite use:

   ```sql
   ALTER TABLE queue_jobs ADD COLUMN metadata_json TEXT NULL;
   ALTER TABLE queue_jobs ADD COLUMN processing_token TEXT NULL;
   ```

   MySQL uses:

   ```sql
   ALTER TABLE queue_jobs ADD COLUMN metadata_json TEXT NULL;
   ALTER TABLE queue_jobs ADD COLUMN processing_token VARCHAR(64) NULL;
   ```

   When automatic migration is enabled, quiesce the old SQL worker fleet before starting the new binary; new-worker startup adds both columns before polling. Automatic migration does not make mixed old/new SQL workers safe. When migration is disabled, readiness and worker startup validate that both queue objects are base-table relations, including PostgreSQL partitioned tables, and that every column used by the current runtime is present. An empty, view-backed, or incomplete schema fails closed without queue DDL. After deployment tooling installs the complete schema, the same runtime can retry readiness and startup. This validation checks presence, not write permissions, exact SQL types, constraints, or performance indexes, so deployment tooling must still apply the dialect-correct canonical schema.
2. Deploy the new worker-capable release while producers include `queue.WithLegacyDirectEnvelope()`. This keeps all producers on `bus:job` until every consumer has been replaced. For SQL, this is a fleet replacement after the old workers have stopped, not a rolling overlap.
3. Verify no old consumers remain for the target queues.
4. Remove `WithLegacyDirectEnvelope` from producers to enable canonical direct delivery.
5. Before rolling workers back, restore legacy producer emission and drain every direct-delivery backlog with the new workers. For SQL, quiesce every new worker after the drain and before starting any old worker binary. The two additive columns can remain in place; old binaries ignore them. Only then may old workers return.

For non-SQL backends, do not run old and new consumers after step 4. The failure mode differs by backend: SQS and RabbitMQ can delete or acknowledge an unknown application type; Redis can retry and archive it; Core NATS can drop it and its broadcast model can also duplicate work during overlapping consumer cutovers. Core NATS therefore requires a coordinated consumer/producer switch rather than a durability claim. SQL has the stricter boundary described above: old and new SQL workers must never overlap during rollout or rollback because generation fencing is independent of the direct-delivery envelope format.

SQL producers have a separate `UniqueFor` rolling-upgrade boundary. Older releases stored an unprefixed digest of the physical queue, type, and payload, while this release uses the canonical version-one logical identity. A current SQL dispatch atomically claims both identities in the same transaction as its queue row. An outstanding exact historical lock or canonical lock rejects the dispatch, an expired historical lock is renewed, and any collision or storage failure rolls back both claims and the queue row. This protects mixed producer versions when their physical queue, type, and payload bytes match exactly; it does not relax the no-overlap rule for SQL worker generations.

Pre-version high-level workflow envelopes contained freshly generated correlation values. Independently dispatched equivalent work therefore does not share an exact historical key, even when its logical type and payload match. Stop those old producers and wait at least their longest live `UniqueFor` duration before starting new producers, or explicitly accept a transient logical duplicate window. Stable low-level producers whose physical identity is unchanged may overlap because both versions contend on the historical key.

The current release retains dual claims unconditionally. A future release may stop writing historical keys only after the last old SQL producer has been removed and at least the longest `UniqueFor` duration it could have written has elapsed. Operators do not need to delete existing lock rows; normal expiry pruning removes both formats. The historical delimiter format can conflate distinct canonical jobs, such as type `a` with payload `b:c` and type `a:b` with payload `c` on the same queue, so the transition conservatively retains those false collisions until historical claiming is retired. Canonical version-one identity provides stable logical uniqueness for new work.

## Queue v0.4.1 orchestration cutover

Queue v0.4.1 includes chains, batches, closure callbacks, and named continuations. Finish accepted work on v0.4.1 before upgrading the workers that poll those queues.

1. Stop entry points that start new chains, batches, or application workflows hosted by Queue. Check scheduled producers and handlers that can start more orchestration. Keep the v0.4.1 workers, handlers, and workflow stores available so accepted work can finish.
2. Gather the dispatched chain and batch IDs from your application. Use `FindChain` and `FindBatch` on the v0.4.1 queue to check those IDs. If you need to recover IDs, use your store or Temporal namespace's inspection tools.
3. Wait for each chain or batch to reach a terminal state. For runs with named hooks, also use `FindContinuations` to check that every triggered invocation has settled. Check your broker and application telemetry for outstanding callbacks, retries, delayed jobs, and active handlers before stopping the legacy workers.
4. If you used the Temporal driver for orchestration, check your namespace for open coordinator executions and application workflows registered through `temporalqueue.Config.Register`. Keep compatible workers, registrations, and codecs running until those executions finish. Isolate both the workflow and activity task queues if the new Queue workers need to run in parallel.
5. Upgrade the Queue modules together. Point new orchestration at your application-owned workflow engine, then dispatch individual jobs through Queue.

Keep the v0.4.1 deployment and its workflow state for rollback. Queue preserves existing workflow tables during the upgrade. If you need a longer drain, leave v0.4.1 workers on the original queues. Route new work to separate queues that only new workers poll.

### Upgrade the root and driver modules together

An application that only dispatches ordinary jobs still needs compatible driver versions. Upgrade `github.com/goforj/queue` and every Queue driver module the application uses in the same change. For SQLite, PostgreSQL, or MySQL, include `github.com/goforj/queue/driver/sqlqueuecore`. Pin the same release tag for each module. For example, set `QUEUE_VERSION` to the target release tag and run these commands for an application that uses PostgreSQL:

```sh
GOWORK=off go get "github.com/goforj/queue@${QUEUE_VERSION}" \
  "github.com/goforj/queue/driver/postgresqueue@${QUEUE_VERSION}" \
  "github.com/goforj/queue/driver/sqlqueuecore@${QUEUE_VERSION}"
GOWORK=off go test ./...
```

Roll back the same module set together. Keep the task queue, job registrations, and serialization settings needed by any accepted jobs.

### Update observers

Update filters and dashboards for `job_started`, `job_succeeded`, and `job_failed` to accept the new `job` layer. During a mixed-version deployment, accept both `workflow` and `job` for those event kinds. Ordinary job events retain schema version 1 and their correlation IDs. Remove references to the deleted `Event.ChainID`, `Event.BatchID`, and workflow event kinds.

## Trace propagation

Use `queue.WithContextPropagator(propagator)` on the producer and worker to carry trace metadata across transports. Queue stores the selected fields in delivery metadata and preserves the worker's deadline and cancellation when it restores them. Workers also understand the context field in legacy delivery envelopes.

## Compatibility classification

These changes apply when upgrading from a release that predates direct delivery.

- **Source/API:** Existing root direct-delivery calls retain their signatures. Driver metadata helpers and `WithLegacyDirectEnvelope` are additive advanced APIs. The current release separately removes the retired `bus` package; follow the [legacy API migration guide](legacy-api-migration.md).
- **Configuration:** Direct-delivery configuration remains valid and the migration option is temporary and opt-in. The current release separately replaces root `Config.Observer` with `queue.WithObserver` as described in the legacy API migration guide.
- **Persisted data:** SQL adds two nullable columns, `metadata_json` and `processing_token`. Existing rows remain readable and retain `NULL` in both columns; old producers can continue inserting rows that omit them after migration. During the uniqueness transition, each accepted SQL `UniqueFor` dispatch stores both historical and canonical lock rows in the existing table. Existing locks are not rewritten, and expiry pruning removes both formats.
- **Wire:** New root direct deliveries use the application type and payload plus optional transport metadata. The legacy `bus:job` compatibility envelope remains readable during the ordinary delivery rollout. Chain, batch, callback, and continuation deliveries require compatible legacy workers and must drain before upgrade.
- **Runtime behavior:** Exact `Job.PayloadBytes()` are delivered without a JSON re-marshal. Arbitrary bytes now reach the handler; `Message.Bind` reports a JSON error only if the application chooses to bind non-JSON bytes. An absent payload remains absent instead of becoming literal JSON `null`.
- **Operations:** Worker-first rollout and backlog-aware rollback are required as described above. SQL additionally requires complete old/new worker-fleet separation in both directions.
- **Minimum Go version:** Unchanged.

Logical uniqueness remains on the version-one queue/type/payload identity. Direct and legacy-envelope forms therefore collide within the same declared backend scope, and dispatch/job correlation does not change the key. SQL's additional historical claim exists only to preserve outstanding pre-version locks during producer upgrades.
