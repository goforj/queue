# Integration Scenarios Roadmap

This document tracks queue-runtime reliability integration scenarios across all enabled backends.

## Current baseline

Implemented in `integration/all/integration_scenarios_test.go` via `TestIntegrationScenarios_AllBackends` for enabled backends (`redis`, `mysql`, `postgres`, `sqlite`, `nats`, `sqs`, `rabbitmq`).

Named scenarios currently enforced:

- `scenario_register_handler`
- `scenario_startworkers_idempotent`
- `scenario_dispatch_burst`
- `scenario_wait_all_processed`
- `scenario_poison_message_max_retry`
- `scenario_worker_restart_recovery`
- `scenario_bind_invalid_json`
- `scenario_unique_queue_scope`
- `scenario_dispatch_context_cancellation`
  - `scenario_dispatch_context_precanceled`
  - `scenario_dispatch_context_deadline_exceeded`
  - `scenario_dispatch_context_followup_health`
- `scenario_shutdown_during_delay_retry`
- `scenario_multi_worker_contention`
- `scenario_duplicate_delivery_idempotency`
- `scenario_dispatch_during_broker_fault`
- `scenario_consume_after_broker_recovery`
- `scenario_ordering_contract`
  - `scenario_ordering_single_worker_fifo`
  - `scenario_ordering_multi_worker_best_effort`
  - `scenario_ordering_delayed_immediate_mix`
  - `scenario_ordering_retry_reorder_allowed` (capability-gated)
- `scenario_retry_delay_timing_windows`
  - `scenario_delay_not_before_window`
  - `scenario_retry_backoff_not_before_window` (capability-gated)
- `scenario_backpressure_saturation`
- `scenario_payload_large`
- `scenario_config_option_fuzz`
- `scenario_shutdown_idempotent`

Optional soak scenario (enabled with `RUN_SOAK=1`):
- `scenario_soak_mixed_load`

Scheduled Redis fault scenario (enabled with `RUN_CHAOS=1`):
- `TestIntegrationChaos_RedisBrokerDisconnectRedelivery`

## Latest trust snapshot

Last full run (local, Docker/testcontainers):
- Date: February 19, 2026
- Command: `INTEGRATION_BACKEND=all GOCACHE=/tmp/queue-gocache go test -tags=integration ./integration/... -count=1`
- Result: **pass**

Scenario suite status (`TestIntegrationScenarios_AllBackends`):

| Backend | Status | Notes |
|:--|:--:|:--|
| Redis | pass | Baseline scenarios passed (soak intentionally skipped without `RUN_SOAK=1`). |
| MySQL | pass | Baseline scenarios passed; ordering scenario capability-gated (skipped). |
| Postgres | pass | Baseline scenarios passed; ordering scenario capability-gated (skipped). |
| SQLite | pass | Baseline scenarios passed; capability-gated scenarios skipped as expected. |
| NATS | pass | Baseline scenarios passed with capability-based skips (ordering/restart/fault injection). |
| SQS | pass | Baseline scenarios passed with expected capability-gated skips (ordering/restart/fault injection). |
| RabbitMQ | pass | Baseline scenarios passed with expected capability-gated skips (ordering/fault injection). |

Observability suite status (`TestObservabilityIntegration_AllBackends`):

- Passed across all enabled backends in current run.
- `TestObservabilityIntegration_PauseResumeSupport_AllBackends` also passed for supported backends.

What this proves today:

- Worker lifecycle idempotency (`StartWorkers` and `Shutdown` are safe when called twice).
- Concurrent dispatch pressure with mixed job options (`Delay`, `Timeout`, `Retry`, `Backoff` where supported).
- Payload decode path with `Job.Bind`.
- Poison-message behavior is enforced per-backend capability in the fixture matrix (retry ceiling where supported, plus healthy-job recovery after poison).
- Worker restart recovery is validated only on backends marked restart-capable in the fixture matrix.
- Invalid JSON payload decode behavior via `Job.Bind` is exercised, followed by successful processing of a valid payload.
- Queue-scoped uniqueness is validated (same queue duplicate rejected, different queue accepted).
- Dispatch context-cancellation behavior is validated per backend capability for pre-canceled and deadline-exceeded contexts, with healthy follow-up job processing.
- Shutdown during delayed and retry workloads is validated with restart/recovery checks on supported backends.
- Multi-worker contention is validated for deterministic backends to ensure single successful processing per job.
- Duplicate-delivery idempotency patterns are validated under forced retry with single side-effect commit.
- Broker fault injection and consume-after-recovery flow is validated on supported backends.
- Redis broker disconnect during an active handler is validated through failed acknowledgement, same-task lease recovery, and redelivery without consuming the application's zero-retry budget. The handler's idempotency key keeps its side-effect commit count at one.
- FIFO ordering is validated only in the constrained `scenario_ordering_single_worker_fifo` sub-scenario for backends marked ordering-capable.
- `scenario_ordering_multi_worker_best_effort` explicitly treats concurrent-worker ordering as a non-guarantee and only asserts completion/correctness.
- Delayed/immediate and retry-based reordering behavior is explicitly exercised to avoid over-claiming FIFO semantics.
- Delay and retry timing-window semantics are validated as "not before" guarantees with backend-tolerant timing slack.
- Backpressure saturation preserves forward progress and probe processing.
- Large payload handling is validated end-to-end.
- Config/job-option fuzz coverage validates mixed option combinations across backends for stability.
- Long-run soak mixed-load behavior is available via opt-in (`RUN_SOAK=1`).
- RabbitMQ delayed/retry durability now uses broker-side delay queues (TTL + dead-letter) so delayed work survives worker restarts.
- Redis dispatch now applies a default job timeout when none is provided, preventing timeout/deadline-missing runtime edge cases.
- End-to-end completion for successfully dispatched jobs.

## Next scenarios

Large and edge payload behavior
- Candidate scenario: `scenario_payload_bind_invalid_json`.
- Goal: verify near-limit payloads, empty payloads, malformed payload decode handling.
- Status: planned.

Backpressure and queue saturation
- Candidate scenario: `scenario_backpressure_saturation` extensions.
- Goal: extend with stricter queue-depth and latency threshold assertions.
- Status: planned.

Context cancellation, shutdown, and timing races
- Candidate scenario: `scenario_shutdown_during_delay_retry` extensions.
- Goal: extend timing/race invariants under heavier mixed traffic and repeated runs.
- Status: partially complete (`scenario_retry_delay_timing_windows` adds baseline not-before timing assertions for delay/retry).

Multi-worker contention
- Candidate scenario: `scenario_multi_worker_contention` extensions.
- Goal: extend with larger fan-out and churn (workers joining/leaving mid-run).
- Status: planned.

Config/job-option fuzzing
- Candidate scenario: `scenario_config_option_fuzz` extensions.
- Goal: extend with invalid-combination mutation buckets and error-shape assertions.
- Status: planned.

Observability contract
- Candidate scenario: `scenario_observability_contract`.
- Goal: once hooks exist, assert emitted counters/events for dispatch, success, retry, fail, duplicate.
- Status: complete (implemented in `observability_integration_test.go` via `TestObservabilityIntegration_AllBackends` and `TestObservabilityIntegration_PauseResumeSupport_AllBackends`).

## Execution model

- `smoke`: always-on integration scenarios (current baseline).
- `chaos`: scheduled fault-injection and recovery scenarios (`TestIntegrationChaos_RedisBrokerDisconnectRedelivery`, `scenario_dispatch_during_broker_fault`, `scenario_consume_after_broker_recovery`, `scenario_worker_restart_recovery`, `scenario_worker_restart_delay_recovery`, and race-heavy scenarios).
- `soak`: extended runtime scenarios for local runs and manual workflow dispatches.

## Run a timed soak locally

With Docker running, start a one-hour soak from the repository root. The test starts disposable Redis and PostgreSQL containers.

```sh
INTEGRATION_BACKEND=redis,postgres RUN_SOAK=1 QUEUE_SOAK_DURATION=1h \
  go -C integration test -tags=integration -count=1 -timeout=70m -v \
  -run '^TestIntegrationScenarios_AllBackends$/^(redis|postgres)$/^scenario_soak_mixed_load$' ./all
```

Each backend receives up to 100 jobs per second. The summary reports the dispatch rate, peak backlog, drain time, and time from dispatch to handler start. Each dispatch gets a 15-second context deadline. The summary counts dispatches that take more than five seconds. The test reconciles job IDs after draining and fails on missing, duplicate, or unexpected deliveries.

## Timing guardrails

Selected scenarios emit duration lines in the test output (for example: `[sqs][scenario_worker_restart_recovery] duration=1.118s`).

CI (`.github/workflows/soak.yml`) collects these logs and publishes parsed duration summaries as artifacts and job summaries for:
- `benchmark-smoke` (performance regression alarms; see `docs/performance-smoke.md`)
- `integration-evidence`
- `integration-soak`
- `integration-chaos`
- `integration-flake-repeat` (repeated timing/concurrency probes with per-scenario flake-rate summaries)

Flake-repeat review process and artifact expectations are documented in `docs/flake-log.md`. Release candidates should be reviewed against the latest `integration-flake-repeat` artifacts before sign-off.

Duration thresholds can be tuned via environment variables. Override precedence is:

1. `SCENARIO_DURATION_LIMIT_SECONDS_<SCENARIO>_<BACKEND>`
2. `SCENARIO_DURATION_LIMIT_SECONDS_<SCENARIO>`
3. `SCENARIO_DURATION_LIMIT_SECONDS_<BACKEND>`
4. `SCENARIO_DURATION_LIMIT_SECONDS`

Names are normalized to uppercase with non-alphanumeric characters converted to `_`.

Examples:
- `SCENARIO_DURATION_LIMIT_SECONDS=90`
- `SCENARIO_DURATION_LIMIT_SECONDS_SQS=60`
- `SCENARIO_DURATION_LIMIT_SECONDS_SCENARIO_WORKER_RESTART_RECOVERY=30`
- `SCENARIO_DURATION_LIMIT_SECONDS_SCENARIO_WORKER_RESTART_RECOVERY_SQS=45`

## Temporal production contract

The required `temporal` backend matrix runs `integration/temporal` against the pinned server image in `integration/testenv/temporal_image.go`. It uses public queue construction and registration, and fails server startup rather than silently skipping a selected backend.

The production suite covers original job bytes and attempts, no-worker state, retry ordering and exhaustion, combined/split worker roles, shutdown, SDK failure propagation, lost-start reconciliation, reset rejection, resource isolation, shared remote activity capacity, protected internal execution history and diagnostics, and public-driver worker recovery. Process barriers cover a handler effect before acknowledgement. Temporal histories hold the driver's transport state for ordinary Queue jobs.

Temporal rejects portable uniqueness and unsupported administration, so the legacy all-backend scenario list does not imply those capabilities. Its dedicated required scenario inventory is enforced by `check_integration_scenarios_contract.sh` and its module is included in race, release, coverage and dependency inventories.
