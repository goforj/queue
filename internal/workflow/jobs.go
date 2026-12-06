package workflow

import (
	"context"
	"time"

	"github.com/goforj/queue/busruntime"
	"github.com/goforj/queue/internal/job"
)

// JobConfig retains the internal compatibility name for Queue-owned execution.
type JobConfig = job.JobConfig

// Jobs retains the internal compatibility name for Queue-owned execution.
type Jobs = job.Jobs

// Job retains the internal compatibility name for Queue-owned execution.
type Job = job.Job

// Handler retains the internal compatibility name for Queue-owned execution.
type Handler = job.Handler

// Context retains the internal compatibility name for Queue-owned execution.
type Context = job.Context

// JobOptions retains the internal compatibility name for Queue-owned execution.
type JobOptions = job.JobOptions

// DispatchResult retains the internal compatibility name for Queue-owned execution.
type DispatchResult = job.DispatchResult

// StoredJob retains the internal compatibility name for Queue-owned execution.
type StoredJob = job.StoredJob

// Next retains the internal compatibility name for Queue-owned execution.
type Next = job.Next

// Middleware retains the internal compatibility name for Queue-owned execution.
type Middleware = job.Middleware

// Event retains the internal compatibility name for Queue-owned execution.
type Event = job.Event

// EventKind retains the internal compatibility name for Queue-owned execution.
type EventKind = job.EventKind

// Observer retains the internal compatibility name for Queue-owned execution.
type Observer = job.Observer

// ObserverFunc retains the internal compatibility name for Queue-owned execution.
type ObserverFunc = job.ObserverFunc

// NewJobs retains the internal compatibility entry point.
func NewJobs(q any, cfg JobConfig) (*Jobs, error) { return job.NewJobs(q, cfg) }

// NewJob retains the internal compatibility entry point.
func NewJob(jobType string, payload any) Job { return job.NewJob(jobType, payload) }

// NewContext retains the internal compatibility entry point.
func NewContext(schemaVersion int, dispatchID, jobID, chainID, batchID string, attempt int, jobType string, payload []byte) Context {
	return job.NewContext(schemaVersion, dispatchID, jobID, chainID, batchID, attempt, jobType, payload)
}

// MultiObserver retains the internal compatibility entry point.
func MultiObserver(observers ...Observer) Observer { return job.MultiObserver(observers...) }

// ErrHandlerNotRegistered retains the internal compatibility entry point.
var ErrHandlerNotRegistered = job.ErrHandlerNotRegistered

// EventDispatchStarted retains its existing observer kind.
const EventDispatchStarted = job.EventDispatchStarted

// EventDispatchSucceeded retains its existing observer kind.
const EventDispatchSucceeded = job.EventDispatchSucceeded

// EventDispatchFailed retains its existing observer kind.
const EventDispatchFailed = job.EventDispatchFailed

// EventJobStarted retains its existing observer kind.
const EventJobStarted = job.EventJobStarted

// EventJobSucceeded retains its existing observer kind.
const EventJobSucceeded = job.EventJobSucceeded

// EventJobFailed retains its existing observer kind.
const EventJobFailed = job.EventJobFailed

// EventChainStarted retains its existing observer kind.
const EventChainStarted = job.EventChainStarted

// EventChainAdvanced retains its existing observer kind.
const EventChainAdvanced = job.EventChainAdvanced

// EventChainCompleted retains its existing observer kind.
const EventChainCompleted = job.EventChainCompleted

// EventChainFailed retains its existing observer kind.
const EventChainFailed = job.EventChainFailed

// EventBatchStarted retains its existing observer kind.
const EventBatchStarted = job.EventBatchStarted

// EventBatchProgressed retains its existing observer kind.
const EventBatchProgressed = job.EventBatchProgressed

// EventBatchCompleted retains its existing observer kind.
const EventBatchCompleted = job.EventBatchCompleted

// EventBatchFailed retains its existing observer kind.
const EventBatchFailed = job.EventBatchFailed

// EventBatchCancelled retains its existing observer kind.
const EventBatchCancelled = job.EventBatchCancelled

// EventCallbackStarted retains its existing observer kind.
const EventCallbackStarted = job.EventCallbackStarted

// EventCallbackSucceeded retains its existing observer kind.
const EventCallbackSucceeded = job.EventCallbackSucceeded

// EventCallbackFailed retains its existing observer kind.
const EventCallbackFailed = job.EventCallbackFailed

// envelope preserves the frozen version-one compatibility representation.
type envelope = job.Envelope

// storedJobOutcome keeps coordination receipt ownership separate from execution.
type storedJobOutcome struct {
	env               envelope
	attempt           busruntime.DeliveryAttempt
	started, finished time.Time
	err               error
}

// executeStoredJobAttempt delegates execution while keeping the outcome pending workflow persistence.
func (r *runtime) executeStoredJobAttempt(ctx context.Context, env envelope) storedJobOutcome {
	outcome := r.ExecuteAttempt(ctx, env)
	return storedJobOutcome{env: outcome.Envelope, attempt: outcome.Attempt, started: outcome.Started, finished: outcome.Finished, err: outcome.Err}
}

// emitStoredJobOutcome publishes facts after coordination has committed its state.
func (r *runtime) emitStoredJobOutcome(ctx context.Context, outcome storedJobOutcome) {
	r.EmitOutcome(ctx, job.Outcome{Envelope: outcome.env, Attempt: outcome.attempt, Started: outcome.started, Finished: outcome.finished, Err: outcome.err})
}

// dispatchEnvelope sends coordination deliveries through the shared transport policy.
func (r *runtime) dispatchEnvelope(ctx context.Context, name string, env envelope) error {
	return r.DispatchEnvelope(ctx, name, env)
}

// emit shares settlement deferral and observer isolation with ordinary execution.
func (r *runtime) emit(ctx context.Context, event Event) { r.Emit(ctx, event) }

// now shares the execution clock with workflow state.
func (r *runtime) now() time.Time { return r.Now() }

// newID shares the frozen execution compatibility policy.
func newID(prefix string) string { return job.NewID(prefix) }

// toStoredJob shares the frozen execution compatibility policy.
func toStoredJob(value Job) (StoredJob, error) { return job.ToStoredJob(value) }

// storedJobEventKey shares the frozen execution compatibility policy.
func storedJobEventKey(value StoredJob) string { return job.StoredJobEventKey(value) }

// storedJobOutcomeFactID preserves the observer identity used by recovered receipts.
func storedJobOutcomeFactID(kind EventKind, outcome storedJobOutcome) string {
	return job.OutcomeFactID(kind, job.Outcome{Envelope: outcome.env, Attempt: outcome.attempt, Started: outcome.started, Finished: outcome.finished, Err: outcome.err})
}

// stableWorkflowFactID shares the frozen execution compatibility policy.
func stableWorkflowFactID(kind EventKind, identity ...string) string {
	return job.StableWorkflowFactID(kind, identity...)
}

// applyDeliveryAttempt shares the frozen execution compatibility policy.
func applyDeliveryAttempt(ctx context.Context, env *envelope) busruntime.DeliveryAttempt {
	return job.ApplyDeliveryAttempt(ctx, env)
}

// acceptedDispatchExecutionError shares enqueue acceptance classification with ordinary jobs.
func acceptedDispatchExecutionError(err error) (error, bool) {
	return job.AcceptedDispatchExecutionError(err)
}
