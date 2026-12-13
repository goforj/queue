# Production Configuration Guidance (Baseline)

This document provides baseline configuration guidance for `queue` in production deployments.

Treat these values as starting points. Tune them using workload measurements, integration/soak evidence, and your SLOs.

## General Principles

- Handlers should be idempotent. Durable backends may redeliver around settlement failures; Core NATS is currently ephemeral and does not provide an at-least-once queue guarantee.
- Start with conservative concurrency, then increase while watching:
  - processing latency
  - retry/failure rate
  - backlog depth
  - dependency saturation (DB/API/broker)
- Prefer explicit queue names for critical workloads (`OnQueue("critical")`) and separate worker pools per queue priority.

## Core Queue Runtime Settings

### `Workers(count)`

Use `q.WithWorkers(count)` to control worker concurrency.

Guidance:

- Start with `1-4` workers per process for new services.
- Scale horizontally first if handlers are I/O bound and dependencies are shared.
- Increase per-process workers when:
  - CPU and memory headroom exists
  - dependency limits are not saturating
  - queue backlog grows faster than workers can drain

Watch for:

- rising retries/failures after increasing workers
- downstream rate limiting
- DB connection pool exhaustion (DB backends)

### Shutdown deadlines

Shutdown drains operations and handler work already admitted to the current process. For local runtimes that includes accepted delayed jobs; durable database or broker backlog remains stored for another worker or process restart. Supply a context deadline that covers the longest in-flight handler, local accepted delay, and settlement time. If the deadline expires, shutdown returns the context error; call it again with a fresh context to continue retryable cleanup.

Root operations admitted before draining hold a lifecycle lease, while new public work is rejected after draining begins. Local delayed jobs accepted before shutdown remain part of the active runtime drain.

Successful shutdown is terminal for that queue instance. Construct a new queue to restart processing; repeated shutdown calls remain idempotent, while a failed cleanup attempt can be retried with a fresh context.

## Job Retry / Backoff Guidance

### Retries (`Job.Retry(n)`)

Use retries for transient failures only.

Starting points:

- network/transient dependency failures: `Retry(3)` to `Retry(5)`
- user/data validation failures: no retry (return terminal failure path)

### Backoff (`Job.Backoff(d)`)

Use backoff to avoid retry storms.

Starting points:

- transient API/DB errors: `250ms` to `2s` backoff
- high-contention jobs: start around `500ms` and tune based on throughput

Notes:

- Backend behavior differs (see `docs/backend-guarantees.md`).
- Shared integration suite capability gates should be treated as the tested contract.

## Backend-Specific Guidance

### Redis (`DriverRedis`)

Use a standalone Redis database with persistence and `noeviction`. For existing Asynq keys and dashboards, choose `asynqqueue`. Read the [rollout guide](../driver/redisqueue/README.md) before changing drivers.

Starting points:

- separate queues for latency-sensitive vs bulk jobs
- monitor retry/archive churn and queue depth closely
- validate worker concurrency against Redis CPU/network and downstream dependencies

### MySQL / Postgres / SQLite (`DriverDatabase`)

Good default when:

- you want a durable queue in the same operational footprint as your app DB (MySQL/Postgres)
- local/dev simplicity matters (`sqlite`)

Starting points:

- ensure DB connection pool is sized for worker concurrency + app traffic
- keep worker concurrency modest initially (`1-4` per process)
- monitor query latency and stale-processing recovery events (`process_recovered`)

Important DB recovery settings (`mysqlqueue.Config`, `postgresqueue.Config`, or `sqlitequeue.Config`, passed to the corresponding `NewWithConfig` constructor):

- `ProcessingRecoveryGrace` (default `2s` when non-positive)
  - added to a job's positive timeout before its `processing` row is eligible for stale recovery
  - increase only if timed-out handlers may still be settling when recovery begins
- `ProcessingLeaseNoTimeout` (default `5m` when non-positive)
  - minimum processing age before a job with no positive timeout is eligible for stale recovery
  - increase for longer-running jobs that intentionally omit a timeout

The same fields are available on the advanced `queue.DatabaseConfig`; they are not fields of `queue.Config`.

SQL processing claims are fenced by generation IDs. Each worker applies its recovery grace and no-timeout lease across the shared `queue_jobs` table. Use the same recovery settings for workers that share the table, including workers on different queue names. Recovery can redeliver a job, so make handler side effects idempotent. See the [direct delivery migration guide](direct-delivery-migration.md) for schema and rollout steps.

Schema migration ownership:

- queue-table startup migrations are enabled by default; set `DisableAutoMigrate: true` on `sqlitequeue.Config`, `mysqlqueue.Config`, `postgresqueue.Config`, or the advanced `queue.DatabaseConfig` when deployment tooling owns queue tables
- in managed queue mode, readiness and startup perform no queue DDL and require `queue_jobs` and `queue_unique_locks` to be base-table relations, including PostgreSQL partitioned tables, with every column the current runtime reads or writes; empty, view-backed, and incomplete schemas fail before workers poll
- managed queue validation checks presence, not write permissions, exact SQL types, constraints, or performance indexes; install the complete dialect-correct canonical schema rather than treating a successful check as a schema-lint or query-performance guarantee
- a failed managed queue check is retryable on the same runtime after deployment tooling installs or repairs the schema; canonical preprovisioned schemas are exercised through readiness, uniqueness, dispatch, and consumption on SQLite, MySQL, and PostgreSQL
When tuning:

- longer leases reduce false-positive recovery
- shorter leases reduce time-to-recovery after worker crashes
- validate changes with crash/restart scenarios and soak runs

### NATS (`DriverNATS`)

Good default when:

- you already operate NATS and want lightweight broker integration

Starting points:

- use Core NATS only where ephemeral broadcast delivery is acceptable; this adapter is not a durable competing-consumer work queue
- use conservative concurrency while validating duplicate/ordering expectations
- do not rely on delayed/retry survival across disconnect, process shutdown, or periods with no subscriber

### SQS (`DriverSQS`)

Good default when:

- you are on AWS and want managed queue infrastructure

Starting points:

- partition critical and bulk jobs into separate queues
- validate handler duration vs SQS visibility timeout behavior in your environment
- size visibility for sequential processing of the messages returned by one receive; workers do not yet extend visibility while handlers run
- monitor duplicate deliveries and end-to-end latency under retries

Operational note:

- Local integration tests use LocalStack; production behavior must still be validated in AWS.

### RabbitMQ (`DriverRabbitMQ`)

Good default when:

- RabbitMQ is already a first-class platform dependency

Starting points:

- separate queues by priority/workload class
- validate restart/retry behavior and throughput under your expected publish/consume rate
- watch connection/channel health and reconnect churn

Operational note:

- workers do not currently reconnect after their delivery channel closes; replace the runtime after connection loss
- AMQP dialing and resource closure may exceed a lifecycle context deadline, so supervise shutdown at the process level

## Queue Layout Recommendations

Use multiple queues when workloads differ materially by:

- latency sensitivity
- expected runtime
- retry behavior
- dependency target (for blast-radius isolation)

Example layout:

- `critical`
- `default`
- `bulk`

Run dedicated workers (or worker pools) per queue class when needed.

## Observability Hooks (Enable Early)

At minimum, wire:

- one observer with `queue.WithObserver(...)` for queue, worker, and job events

Track and alert on:

- `process_failed`
- `process_retried`
- `republish_failed`
- `settlement_failed`
- `process_recovered` (DB backends)

See:

- `docs/metrics-contract.md`
- `docs/ops-alerts.md`
- `docs/runbooks/`

## Rollout Checklist (Per Service)

- Start with low concurrency and one or two queues
- Enable observers and dashboards before production traffic
- Run a canary deployment
- Verify backlog, latency, retry rate, and duplicate behavior
- Increase concurrency gradually
- Record final chosen values and rationale

## GA Completion Criteria for This Document

Before GA, expand this baseline with:

- backend-specific recommended ranges derived from soak/benchmark evidence
- SQS visibility timeout guidance with concrete examples
- DB connection pool sizing examples tied to worker concurrency
- links to production dashboards and runbooks
