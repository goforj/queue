# Metrics and events contract

Queue sends `queue.Event` values to the observer installed with `queue.WithObserver`. `Event.Layer` identifies queue operations, physical worker attempts, and logical job execution.

Use this contract to name log fields and metric labels consistently. Event semantics can differ at driver settlement boundaries, so record the driver with every observation.

## Event fields

Current event kinds include dispatch (`dispatch_*`), enqueue (`enqueue_*`), queue control (`queue_paused`, `queue_resumed`), processing (`process_*`), internal delivery failures (`republish_failed`, `settlement_failed`), and logical job outcomes (`job_started`, `job_succeeded`, `job_failed`). See the [Queue events contract](events.md) for each kind's meaning.

Use stable lowercase snake case in structured logs:

| Field | Meaning |
| --- | --- |
| `kind` | Event kind. |
| `layer` | `queue`, `worker`, or `job`. |
| `time` | Event timestamp. |
| `schema_version` | Event envelope version. |
| `event_id` | Event identifier. |
| `driver` | Backend or runtime name. |
| `queue` | Effective physical queue name. |
| `job_type` | Application job type. |
| `job_key` | Hash of logical job type and payload for grouping observations. |
| `dispatch_id` | Dispatch correlation ID when known. |
| `job_id` | Delivery correlation ID when known. |
| `attempt` | Current application attempt when applicable. |
| `max_retry` | Configured retry count when applicable. |
| `duration_ms` | Processing duration on completion or failure. |
| `error` | Normalized failure detail when present. |

Do not use `job_key`, `dispatch_id`, or `job_id` as an application idempotency key. Use bounded-cardinality metric labels such as `driver`, `queue`, and `kind`. Avoid IDs, `job_key`, and raw errors as metric labels.

## Suggested metrics

These families can use logs, counters, histograms, or OpenTelemetry instruments:

- `queue_events_total{kind,driver,queue}`
- `queue_dispatch_total{kind,driver,queue}`
- `queue_process_duration_ms{driver,queue,job_type}`
- `queue_enqueue_failures_total{driver,queue}`
- `queue_republish_failed_total{driver,queue}`
- `queue_settlement_failed_total{driver,queue}`
- `queue_process_recovered_total{driver,queue}`

`settlement_failed` means a delivery may run again. Keep it separate from application success and failure totals. The stats collector closes an active attempt when the event includes its physical identity, but unresolved delivery settlement does not increment `Processed` or application `Failed`.

## Compatibility

Event kinds and meanings are public API. Additive event kinds and fields do not change existing meanings. Record incompatible field or semantic changes in a compatibility release and migration guide.

## References

- `observability.go` defines `queue.Event`, its layers, and its kinds.
- [Operations alerts](ops-alerts.md) covers dashboard and alert baselines.
- [Runbooks](runbooks/README.md) covers incident response.
