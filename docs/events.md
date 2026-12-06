# Queue events contract

`queue.WithObserver` installs one observer for queue operations, physical worker attempts, and logical job execution. Observers receive `queue.Event` values. They report runtime activity and do not control delivery.

## Event layers

| Layer | Events | Meaning |
| --- | --- | --- |
| `queue` | `dispatch_*`, `enqueue_*`, `queue_paused`, `queue_resumed` | Public dispatch, backend enqueue, and supported queue-control operations. |
| `worker` | `process_*`, `republish_failed`, `settlement_failed` | Physical delivery attempts and driver settlement. |
| `job` | `job_started`, `job_succeeded`, `job_failed` | Logical application handler attempts and outcomes. |

The event kind narrows the event's meaning. `dispatch_succeeded` means the backend accepted the public dispatch. It does not mean the handler succeeded. `process_succeeded` reports physical handler completion at the boundary supported by that driver. `job_succeeded` reports a logical job success after the handler outcome is known.

## Event kinds

Queue dispatch and enqueue events:

- `EventDispatchStarted`: Public dispatch began.
- `EventDispatchSucceeded`: The backend accepted the public dispatch; synchronous execution may still return an application error.
- `EventDispatchFailed`: Public dispatch failed before backend acceptance.
- `EventEnqueueAccepted`: A job was accepted for enqueue.
- `EventEnqueueRejected`: Enqueue failed.
- `EventEnqueueDuplicate`: Enqueue was rejected as a duplicate.
- `EventEnqueueCanceled`: Context cancellation or deadline expiry prevented enqueue.
- `EventQueuePaused`: Queue consumption was paused.
- `EventQueueResumed`: Queue consumption was resumed.

Worker and job events:

- `EventProcessStarted`: A handler started processing.
- `EventProcessSucceeded`: A handler completed successfully.
- `EventProcessFailed`: A handler returned an error or panicked. Panics are reported before they are rethrown.
- `EventProcessRetried`: Processing began for a numbered application retry attempt. Redelivery may repeat the fact.
- `EventProcessArchived`: A driver confirmed terminal settlement for a failed attempt.
- `EventProcessRecovered`: SQL bulk recovery requeued one stale in-flight claim without loading its identity fields.
- `EventRepublishFailed`: An internal delay or retry republish attempt failed.
- `EventSettlementFailed`: Delivery finalization or broker settlement failed or remained ambiguous.
- `EventJobStarted`: Logical job execution began.
- `EventJobSucceeded`: Logical job execution succeeded.
- `EventJobFailed`: Logical job execution reached a failed outcome.

## Event fields

`Event` carries `SchemaVersion`, `EventID`, `Layer`, `Kind`, `Driver`, `Queue`, `JobType`, `JobKey`, `DispatchID`, `JobID`, `Attempt`, `MaxRetry`, `Scheduled`, `Duration`, `Err`, and `Time`. Fields that do not apply to an event are left at their zero value.

`JobKey` hashes the logical job type and payload. It excludes volatile dispatch IDs and is not guaranteed to be globally unique. Use it to group observations, not as an idempotency token.

## Delivery and settlement

- Dispatch, enqueue, and queue-control events use `EventLayerQueue`.
- Physical attempts use `EventLayerWorker`. `process_retried` appears when processing begins with an application attempt greater than zero. Infrastructure redelivery can repeat the same attempt event.
- Logical handler events use `EventLayerJob`. A missing handler can still produce `job_started` followed by `job_failed`.
- `process_archived` appears only when a driver confirms its terminal archive boundary. SQL currently confirms the fenced transition to `dead`. Other built-in drivers omit this event.
- `process_recovered` reports SQL recovery of stale processing claims. The bulk recovery boundary does not provide job identity fields.
- `settlement_failed` means queue finalization or broker acknowledgement failed or had an unknown result. The delivery may run again.
- A handler panic emits `process_failed` before the runtime applies its backend panic behavior.

The SQL driver waits for a fenced row finalization before emitting positive processing facts. SQS waits for message deletion before reporting successful processing. RabbitMQ waits for acknowledgement confirmation. Other drivers report at their documented handler or transport boundary. Treat every delivery as at least once and make handler side effects idempotent.

## Observer behavior

Observers run synchronously and may be called concurrently by producers and workers. Keep callbacks short and synchronize state that they share. Observer panics are isolated from queue outcomes. Use `ChannelObserver` when you need asynchronous consumption or a drop-if-full policy. Avoid logging raw payloads by default.

## Schema compatibility

`EventKind` names and their meanings are public API. `SchemaVersion` identifies the shared event envelope. Additive event kinds and optional fields do not change existing event meanings. Breaking event changes require an explicit compatibility release and migration guide.
