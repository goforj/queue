package workflow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/goforj/queue/busruntime"
	"github.com/goforj/queue/internal/jobidentity"
	"github.com/goforj/queue/internal/observation"
)

const (
	// schemaVersion keeps the existing private name while the protocol becomes engine-owned.
	schemaVersion = ProtocolSchemaVersion
	// eventSchemaVersion follows the shared observer envelope independently of
	// the workflow delivery protocol used to decode queued messages.
	eventSchemaVersion = observation.EventSchemaVersion
	// internalJob keeps the existing direct-delivery name stable on the wire.
	internalJob = DirectDeliveryType
	// internalJobChainNode keeps the existing chain-delivery name stable on the wire.
	internalJobChainNode = ChainNodeDeliveryType
	// internalJobBatchJob keeps the existing batch-delivery name stable on the wire.
	internalJobBatchJob = BatchJobDeliveryType
	// internalJobCallback keeps the existing callback-delivery name stable on the wire.
	internalJobCallback = CallbackDeliveryType
)

// Engine owns portable coordination and state, independently of ordinary delivery.
type Engine interface {
	// Chain creates a sequential workflow builder.
	Chain(jobs ...Job) ChainBuilder
	// Batch creates an aggregate workflow builder.
	Batch(jobs ...Job) BatchBuilder
	// FindBatch returns persisted aggregate workflow state.
	FindBatch(ctx context.Context, batchID string) (BatchState, error)
	// FindChain returns persisted sequential workflow state.
	FindChain(ctx context.Context, chainID string) (ChainState, error)
	// Prune removes terminal workflow state older than before.
	Prune(ctx context.Context, before time.Time) error
}

// Runtime composes the built-in coordinator and job runtime for internal compatibility callers.
// The public Queue constructs and holds these responsibilities separately.
type Runtime interface {
	Engine
	// Register binds a logical job type to its handler.
	Register(jobType string, handler Handler)
	// Dispatch submits a legacy envelope delivery.
	Dispatch(ctx context.Context, job Job) (DispatchResult, error)
	// DispatchDirect submits a canonical ordinary delivery.
	DispatchDirect(ctx context.Context, job StoredJob) (DispatchResult, error)
	// StartWorkers starts the selected physical runtime.
	StartWorkers(ctx context.Context) error
	// Shutdown drains the selected physical runtime.
	Shutdown(ctx context.Context) error
}

// Option configures one workflow runtime before its internal handlers are registered.
type Option func(*runtime)

// WithoutEphemeralCallbacks disables process-local callback retention for
// recording runtimes that never execute workflow deliveries.
func WithoutEphemeralCallbacks() Option {
	return func(r *runtime) {
		r.ephemeralCallbacksDisabled = true
	}
}

// WithObserver installs an event observer for workflow lifecycle facts.
func WithObserver(observer Observer) Option {
	return func(r *runtime) {
		r.observer = observer
	}
}

// WithStore overrides the orchestration store used for chain/batch/callback state.
func WithStore(store Store) Option {
	return func(r *runtime) {
		if store != nil {
			r.store = store
		}
	}
}

// WithClock overrides the runtime clock used for event/state timestamps.
func WithClock(clock func() time.Time) Option {
	return func(r *runtime) {
		if clock != nil {
			r.now = clock
		}
	}
}

// WithMiddleware appends middleware to the runtime execution chain.
func WithMiddleware(middlewares ...Middleware) Option {
	return func(r *runtime) {
		for _, m := range middlewares {
			if m != nil {
				r.middlewares = append(r.middlewares, m)
			}
		}
	}
}

// New creates a workflow engine using an in-memory orchestration store.
func New(q any, opts ...Option) (Runtime, error) {
	return NewWithStore(q, NewMemoryStore(), opts...)
}

// NewWithStore creates a workflow engine with a custom orchestration store.
func NewWithStore(q any, store Store, opts ...Option) (Runtime, error) {
	jobs, err := NewJobs(q, JobConfig{})
	if err != nil {
		return nil, err
	}
	return newCoordinator(jobs, store, opts...), nil
}

// NewCoordinator attaches built-in workflow deliveries to an existing shared executor.
// It never registers ordinary handlers or starts or shuts down physical workers.
func NewCoordinator(jobs *Jobs, opts ...Option) Engine {
	return newCoordinator(jobs, NewMemoryStore(), opts...)
}

// newCoordinator preserves store defaults and callback ownership for compatibility constructors.
func newCoordinator(jobs *Jobs, store Store, opts ...Option) *runtime {
	if store == nil {
		store = NewMemoryStore()
	}
	r := &runtime{
		Jobs:           jobs,
		store:          store,
		chainCallbacks: make(map[string]chainCallbacks),
		batchCallbacks: make(map[string]batchCallbacks),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	jobs.q.BusRegister(ContinuationDeliveryType, r.handleContinuation)
	jobs.q.BusRegister(internalJobChainNode, r.handleInternalChainNode)
	jobs.q.BusRegister(internalJobBatchJob, r.handleInternalBatchJob)
	jobs.q.BusRegister(internalJobCallback, r.handleInternalCallback)
	return r
}

// asRuntime narrows compatibility inputs to the transport contract required by workflow orchestration.
func asRuntime(v any) (busruntime.Runtime, error) {
	if v == nil {
		return nil, errors.New("queue is required")
	}
	if q, ok := v.(busruntime.Runtime); ok {
		return q, nil
	}
	return nil, fmt.Errorf("queue does not support bus runtime adapter")
}

type runtime struct {
	continuationResource string
	continuationQueue    string
	runner               *continuationRunner
	coordinatorStopped   bool
	*Jobs
	store Store

	mu                         sync.RWMutex
	chainCallbacks             map[string]chainCallbacks
	batchCallbacks             map[string]batchCallbacks
	ephemeralCallbacksDisabled bool
}

var _ Engine = (*runtime)(nil)

// Chain creates a sequential workflow where each job runs only after the prior job succeeds.
func (r *runtime) Chain(jobs ...Job) ChainBuilder {
	return &chainBuilder{r: r, jobs: append([]Job(nil), jobs...)}
}

// Batch creates a parallel workflow and tracks aggregate completion state.
func (r *runtime) Batch(jobs ...Job) BatchBuilder {
	return &batchBuilder{r: r, jobs: append([]Job(nil), jobs...)}
}

// FindBatch returns persisted batch state by id.
func (r *runtime) FindBatch(ctx context.Context, batchID string) (BatchState, error) {
	return r.store.GetBatch(ctx, batchID)
}

// FindChain returns persisted chain state by id.
func (r *runtime) FindChain(ctx context.Context, chainID string) (ChainState, error) {
	return r.store.GetChain(ctx, chainID)
}

// Prune removes terminal orchestration records older than before.
func (r *runtime) Prune(ctx context.Context, before time.Time) error {
	return r.store.Prune(ctx, before)
}

// dispatchCallback schedules only configured ephemeral closures through the same queue delivery path.
func (r *runtime) dispatchCallback(ctx context.Context, base envelope, kind string, err error) error {
	callback, ok := r.callbackEnvelope(base, kind, err)
	if !ok {
		return nil
	}
	return r.dispatchEnvelope(ctx, internalJobCallback, callback)
}

// callbackEnvelope constructs one configured ephemeral callback delivery without coupling invocation to its transport.
func (r *runtime) callbackEnvelope(base envelope, kind string, err error) (envelope, bool) {
	if !r.callbackConfigured(base, kind) {
		return envelope{}, false
	}
	callback := envelope{
		SchemaVersion: schemaVersion,
		DispatchID:    base.DispatchID,
		Kind:          "callback",
		JobID:         newID("job"),
		ChainID:       base.ChainID,
		BatchID:       base.BatchID,
		CallbackKind:  kind,
		Job: StoredJob{
			Type:    base.Job.Type,
			Payload: append([]byte(nil), base.Job.Payload...),
			Options: JobOptions{
				Queue: base.Job.Options.Queue,
			},
		},
	}
	if err != nil {
		callback.Error = err.Error()
	}
	return callback, true
}

// invokeCallbackInline preserves callback lifecycle semantics when initial workflow enqueue never reaches a worker.
func (r *runtime) invokeCallbackInline(ctx context.Context, base envelope, kind string, err error) error {
	callback, ok := r.callbackEnvelope(base, kind, err)
	if !ok {
		return nil
	}
	return r.handleCallbackEnvelope(ctx, callback)
}

// callbackConfigured keeps absent optional closures from becoming artificial callback deliveries and success facts.
func (r *runtime) callbackConfigured(base envelope, kind string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	switch kind {
	case "chain_catch":
		return r.chainCallbacks[base.ChainID].catch != nil
	case "chain_finally":
		return r.chainCallbacks[base.ChainID].finally != nil
	case "batch_catch":
		return r.batchCallbacks[base.BatchID].catch != nil
	case "batch_then":
		return r.batchCallbacks[base.BatchID].then != nil
	case "batch_finally":
		return r.batchCallbacks[base.BatchID].finally != nil
	default:
		return false
	}
}

// recoveredStoredJobSuccess reconstructs only the success identity persisted
// by an immutable transition receipt, never from queue recovery evidence alone.
func recoveredStoredJobSuccess(outcome storedJobOutcome, receipt transitionReceipt, observed time.Time) (storedJobOutcome, error) {
	if receipt.outcome != BatchJobSucceeded {
		return storedJobOutcome{}, errors.New("transition receipt does not own success")
	}
	if err := validateRecoveredTransitionFactIdentity(outcome.env, receipt); err != nil {
		return storedJobOutcome{}, err
	}
	outcome.attempt.Number = receipt.owner.attempt
	outcome.started = observed
	outcome.finished = observed
	outcome.err = nil
	return outcome, nil
}

// validateRecoveredTransitionReceipt proves durable logical identity without
// requiring this physical delivery to own reconstructed observer facts.
func validateRecoveredTransitionReceipt(env envelope, receipt transitionReceipt, requireOwnerJobID bool) error {
	if err := validateTransitionReceiptSupport(receipt); err != nil {
		return err
	}
	if !receipt.owner.valid() {
		return errors.New("transition receipt has incomplete owner identity")
	}
	if env.DispatchID == "" {
		return errors.New("delivery dispatch id is required")
	}
	if env.JobID == "" {
		return errors.New("delivery job id is required")
	}
	if receipt.owner.dispatchID != env.DispatchID {
		return errors.New("transition receipt dispatch does not match delivery")
	}
	if receipt.owner.jobFingerprint != storedJobReceiptFingerprint(env.Job) {
		return errors.New("transition receipt job fingerprint does not match delivery")
	}
	if requireOwnerJobID && receipt.owner.jobID != env.JobID {
		return errors.New("transition receipt member job id does not match delivery")
	}
	return nil
}

// validateRecoveredTransitionFactIdentity requires the exact attempt and
// physical job that originally committed a receipt-backed observer fact.
func validateRecoveredTransitionFactIdentity(env envelope, receipt transitionReceipt) error {
	if err := validateRecoveredTransitionReceipt(env, receipt, true); err != nil {
		return err
	}
	if receipt.owner.attempt != env.Attempt {
		return fmt.Errorf("transition receipt attempt %d does not match delivery attempt %d", receipt.owner.attempt, env.Attempt)
	}
	return nil
}

// transitionReceiptOwnsRecoveredFacts reports whether the recovered physical
// generation, attempt, and job all match the receipt's immutable fact owner.
func transitionReceiptOwnsRecoveredFacts(env envelope, receipt transitionReceipt, provenance busruntime.DeliveryProvenance) bool {
	return provenance.RecoveredGenerationID != "" &&
		receipt.owner.deliveryID == provenance.RecoveredGenerationID &&
		receipt.owner.attempt == env.Attempt &&
		receipt.owner.jobID == env.JobID
}

// transitionClaimFromOutcome binds workflow mutation provenance to the exact
// physical settlement generation currently executing the logical attempt.
func transitionClaimFromOutcome(ctx context.Context, outcome storedJobOutcome) transitionClaim {
	provenance, _ := busruntime.DeliveryProvenanceFromContext(ctx)
	return transitionClaim{
		deliveryID:     provenance.GenerationID,
		attempt:        outcome.env.Attempt,
		dispatchID:     outcome.env.DispatchID,
		jobID:          outcome.env.JobID,
		jobFingerprint: storedJobReceiptFingerprint(outcome.env.Job),
	}
}

// recoveredDeliveryProvenance reports stale-generation evidence without
// confusing it with proof that the earlier generation changed workflow state.
func recoveredDeliveryProvenance(ctx context.Context) (busruntime.DeliveryProvenance, bool) {
	provenance, ok := busruntime.DeliveryProvenanceFromContext(ctx)
	return provenance, ok && provenance.Recovered
}

// markDeliveryTransitionCommitted lets a retaining transport preserve the
// current receipt owner if later workflow infrastructure still needs same-attempt redelivery.
func markDeliveryTransitionCommitted(ctx context.Context, claimedNow, receiptKnown bool) {
	if claimedNow && receiptKnown {
		busruntime.MarkDeliveryApplicationStateCommitted(ctx)
	}
}

// storedJobReceiptFingerprint hashes every immutable job field needed to
// reject a retained row whose observable payload or delivery policy differs.
func storedJobReceiptFingerprint(job StoredJob) string {
	hash := sha256.New()
	values := []string{
		job.Type,
		string(job.Payload),
		job.Options.Queue,
		fmt.Sprintf("%d", job.Options.Delay),
		fmt.Sprintf("%d", job.Options.Timeout),
		fmt.Sprintf("%d", job.Options.Retry),
		fmt.Sprintf("%d", job.Options.Backoff),
		fmt.Sprintf("%d", job.Options.UniqueFor),
	}
	var size [8]byte
	for _, value := range values {
		binary.BigEndian.PutUint64(size[:], uint64(len(value)))
		_, _ = hash.Write(size[:])
		_, _ = hash.Write([]byte(value))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// storedJobOutcomeFactID uses deterministic identity only when canonical
// correlation distinguishes this logical delivery from unrelated legacy or
// malformed inputs that carry the same type and attempt number.
func storedJobOutcomeFactID(kind EventKind, outcome storedJobOutcome) string {
	if kind != EventJobSucceeded || outcome.env.DispatchID == "" || outcome.env.JobID == "" {
		return newID("evt")
	}
	return stableWorkflowFactID(
		kind,
		outcome.env.DispatchID,
		outcome.env.JobID,
		outcome.env.ChainID,
		outcome.env.BatchID,
		outcome.env.Job.Type,
		storedJobEventKey(outcome.env.Job),
		outcome.env.Job.Options.Queue,
		fmt.Sprintf("%d", outcome.env.Attempt),
	)
}

// stableWorkflowFactID length-frames logical identity before hashing so a
// redelivery can republish the same truthful fact without inventing an
// unrelated identifier or conflating differently partitioned values.
func stableWorkflowFactID(kind EventKind, identity ...string) string {
	hash := sha256.New()
	values := make([]string, 0, len(identity)+2)
	values = append(values, fmt.Sprintf("%d", eventSchemaVersion), string(kind))
	values = append(values, identity...)
	var size [8]byte
	for _, value := range values {
		binary.BigEndian.PutUint64(size[:], uint64(len(value)))
		_, _ = hash.Write(size[:])
		_, _ = hash.Write([]byte(value))
	}
	sum := hash.Sum(nil)
	return "evt_" + hex.EncodeToString(sum[:16])
}

// storedJobEventKey keeps workflow facts on the same logical type-and-payload correlation as queue and worker facts.
func storedJobEventKey(job StoredJob) string {
	return jobidentity.ObservedKey(job.Type, job.Payload)
}

// uncommittedMutationError marks state persistence failures for same-attempt infrastructure redelivery.
func uncommittedMutationError(operation string, err error) error {
	return busruntime.Uncommitted(fmt.Errorf("%s: %w", operation, err))
}

// applyDeliveryAttempt replaces the stale envelope attempt with metadata supplied by the physical worker.
func applyDeliveryAttempt(ctx context.Context, env *envelope) busruntime.DeliveryAttempt {
	if attempt, ok := busruntime.DeliveryAttemptFromContext(ctx); ok {
		env.Attempt = attempt.Number
		return attempt
	}
	return busruntime.DeliveryAttempt{
		Number:   env.Attempt,
		MaxRetry: env.Job.Options.Retry,
	}
}

// eventWaitsForDeliverySettlement identifies positive workflow facts that would be false if broker acknowledgement remains unresolved.
func eventWaitsForDeliverySettlement(kind EventKind) bool {
	switch kind {
	case EventJobSucceeded,
		EventChainAdvanced,
		EventChainCompleted,
		EventBatchProgressed,
		EventBatchCompleted,
		EventCallbackSucceeded:
		return true
	default:
		return false
	}
}

// runEphemeralCallback converts application panics into callback failures without unwinding committed workflow state.
func runEphemeralCallback(callback func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if recoveredErr, ok := recovered.(error); ok {
				err = fmt.Errorf("workflow callback panicked: %w", recoveredErr)
				return
			}
			err = fmt.Errorf("workflow callback panicked: %v", recovered)
		}
	}()
	return callback()
}

// StoredJob is the version-one logical job representation embedded in workflow state and delivery envelopes.
type StoredJob struct {
	Type    string     `json:"type"`
	Payload []byte     `json:"payload"`
	Options JobOptions `json:"options"`
}

// toStoredJob validates and serializes an application payload into the stable workflow representation.
func toStoredJob(job Job) (StoredJob, error) {
	if job.Type == "" {
		return StoredJob{}, errors.New("bus job type is required")
	}
	payload, err := json.Marshal(job.Payload)
	if err != nil {
		return StoredJob{}, err
	}
	return StoredJob{
		Type:    job.Type,
		Payload: payload,
		Options: job.Options,
	}, nil
}

type envelope struct {
	Context       json.RawMessage `json:"context,omitempty"`
	SchemaVersion int             `json:"schema_version"`
	DispatchID    string          `json:"dispatch_id"`
	Kind          string          `json:"kind"`
	JobID         string          `json:"job_id"`
	ChainID       string          `json:"chain_id,omitempty"`
	BatchID       string          `json:"batch_id,omitempty"`
	NodeID        string          `json:"node_id,omitempty"`
	Attempt       int             `json:"attempt"`
	Job           StoredJob       `json:"job"`
	CallbackKind  string          `json:"callback_kind,omitempty"`
	Error         string          `json:"error,omitempty"`
}

// newID creates correlation identifiers with the legacy prefix and random hexadecimal shape.
func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// WithContinuationResource scopes competing recovery runners to one physical queue resource.
func WithContinuationResource(resource string) Option {
	return func(r *runtime) { r.continuationResource = resource }
}

// WithContinuationQueue resolves default hook routing into immutable initial definitions.
func WithContinuationQueue(queue string) Option {
	return func(r *runtime) { r.continuationQueue = queue }
}
