package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"goforj.dev/queue/busruntime"
	"goforj.dev/queue/internal/job"
	"goforj.dev/queue/internal/runtimehook"
)

// Permanent marks an error as terminal so workers do not spend the remaining application retry budget on it.
// @group Queue
func Permanent(err error) error {
	return busruntime.Permanent(err)
}

// IsPermanent reports whether an error requests terminal application settlement.
// @group Queue
func IsPermanent(err error) bool {
	return busruntime.IsPermanent(err)
}

// Option configures the high-level queue runtime.
// @group Queue
type Option func(*runtimeOptions)

// runtimeOptions retains explicit supply separately from effective values so
// driver capability checks need not interpret opaque option functions.
type runtimeOptions struct {
	contextPropagator       ContextPropagator
	clock                   func() time.Time
	clockSupplied           bool
	middlewares             []Middleware
	middlewareSupplied      bool
	workersSupplied         bool
	observerSupplied        bool
	decoratorSupplied       bool
	legacyEnvelopeSupplied  bool
	workers                 int
	observer                Observer
	handlerContextDecorator func(context.Context) context.Context
	legacyDirectEnvelope    bool
}

// apply ignores nil options so optional configuration slices compose safely.
func (o *runtimeOptions) apply(opts []Option) {
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
}

// WithObserver installs one observer for queue and worker lifecycle events.
// @group Queue
//
// Example: observe all queue activity
//
//	observer := queue.ObserverFunc(func(_ context.Context, event queue.Event) {
//		_ = event.Kind
//	})
//	q, err := queue.New(queue.Config{Driver: queue.DriverSync}, queue.WithObserver(observer))
//	if err != nil {
//		return
//	}
//	_ = q
func WithObserver(observer Observer) Option {
	return func(o *runtimeOptions) {
		o.observerSupplied = true
		if observer == nil {
			return
		}
		if o.observer == nil {
			o.observer = observer
			return
		}
		o.observer = MultiObserver(o.observer, observer)
	}
}

// WithClock overrides the job runtime clock.
// @group Queue
//
// Example: job clock
//
//	q, err := queue.New(
//		queue.Config{Driver: queue.DriverSync},
//		queue.WithClock(func() time.Time { return time.Unix(0, 0) }),
//	)
//	if err != nil {
//		return
//	}
//	_ = q
func WithClock(clock func() time.Time) Option {
	return func(o *runtimeOptions) {
		o.clockSupplied = true
		if clock != nil {
			o.clock = clock
		}
	}
}

// WithMiddleware appends queue job middleware.
// @group Queue
//
// Example: middleware
//
//	mw := queue.MiddlewareFunc(func(ctx context.Context, m queue.Message, next queue.Next) error {
//		return next(ctx, m)
//	})
//	q, err := queue.New(queue.Config{Driver: queue.DriverSync}, queue.WithMiddleware(mw))
//	if err != nil {
//		return
//	}
//	_ = q
func WithMiddleware(middlewares ...Middleware) Option {
	return func(o *runtimeOptions) {
		o.middlewareSupplied = true
		o.middlewares = append(o.middlewares, middlewares...)
	}
}

// WithWorkers sets desired worker concurrency before StartWorkers.
// It applies to high-level queue constructors (for example NewWorkerpool/New/NewSync).
// @group Queue
//
// Example: constructor workers option
//
//	q, err := queue.NewWorkerpool(
//		queue.WithWorkers(4), // optional; default: runtime.NumCPU() (min 1)
//	)
//	if err != nil {
//		return
//	}
//	_ = q
func WithWorkers(count int) Option {
	return func(o *runtimeOptions) {
		o.workersSupplied = true
		if count <= 0 {
			return
		}
		o.workers = count
	}
}

// WithHandlerContextDecorator decorates queue handler execution context before
// process lifecycle events and handler execution run.
// @group Queue
//
// Example: decorate handler context
//
//	q, err := queue.New(
//		queue.Config{Driver: queue.DriverSync},
//		queue.WithHandlerContextDecorator(func(ctx context.Context) context.Context {
//			return context.WithValue(ctx, "source", "jobs")
//		}),
//	)
//	if err != nil {
//		return
//	}
//	_ = q
func WithHandlerContextDecorator(fn func(context.Context) context.Context) Option {
	return func(o *runtimeOptions) {
		o.decoratorSupplied = true
		o.handlerContextDecorator = fn
	}
}

// WithLegacyDirectEnvelope keeps ordinary dispatches on the version-one
// `bus:job` wire route during a workers-first migration. This mode requires JSON
// payloads and may compact them. Remove this option only
// after every consumer can process canonical direct deliveries. See the
// [direct delivery migration guide] for backend-specific rollout and rollback.
//
// [direct delivery migration guide]: https://github.com/goforj/queue/blob/main/docs/direct-delivery-migration.md
// @group Queue
func WithLegacyDirectEnvelope() Option {
	return func(o *runtimeOptions) {
		o.legacyEnvelopeSupplied = true
		o.legacyDirectEnvelope = true
	}
}

// Queue is the high-level user-facing queue API.
// It owns job execution and the selected driver lifecycle.
// @group Queue
type Queue struct {
	recorder             *fakeRegistrar
	q                    queueRuntime
	jobs                 *job.Jobs
	lifecycle            runtimehook.DriverLifecycle
	legacyDirectEnvelope bool
}

// newHighLevelQueue constructs the selected physical runtime before attaching shared job execution.
func newHighLevelQueue(cfg Config, opts ...Option) (*Queue, error) {
	q, err := newRuntime(cfg)
	if err != nil {
		return nil, err
	}
	return newQueueFromRuntime(q, opts...)
}

// newQueueFromRuntime parses options once so job execution uses typed configuration.
func newQueueFromRuntime(q queueRuntime, opts ...Option) (*Queue, error) {
	var ro runtimeOptions
	ro.apply(opts)
	return newQueueWithDescriptor(q, ro, runtimehook.Descriptor{})
}

// newQueueWithDescriptor configures shared execution and driver lifecycle.
func newQueueWithDescriptor(q queueRuntime, ro runtimeOptions, descriptor runtimehook.Descriptor) (*Queue, error) {
	switch runtime := q.(type) {
	case *nativeQueueRuntime:
		runtime.common.contextPropagator = ro.contextPropagator
	case *externalQueueRuntime:
		runtime.common.contextPropagator = ro.contextPropagator
	}
	observer := attachRuntimeObserver(q, ro.observer)
	if ro.workers > 0 && q != nil {
		q = q.Workers(ro.workers)
	}
	if ro.handlerContextDecorator != nil && q != nil {
		q.setHandlerContextDecorator(ro.handlerContextDecorator)
	}
	var jobObserver job.Observer
	if observer != nil {
		driver := Driver("")
		resolveQueueName := func(queueName string) string {
			return PhysicalQueueName("default", queueName)
		}
		if q != nil {
			driver = q.Driver()
			resolveQueueName = func(queueName string) string {
				if queueName == "" {
					return "default"
				}
				return q.physicalQueueNameOrDefault(queueName)
			}
		}
		jobObserver = jobObserverAdapter{
			driver:           driver,
			resolveQueueName: resolveQueueName,
			observer:         observer,
		}
	}
	jobs, err := job.NewJobs(q, job.JobConfig{
		ContextPropagator: ro.contextPropagator,
		TranslateError:    descriptor.TranslateJobError, PanicError: descriptor.PanicJobError,
		Clock:       ro.clock,
		Observer:    jobObserver,
		Middlewares: middlewaresToJob(ro.middlewares),
	})
	if err != nil {
		return nil, err
	}
	binding := runtimehook.NewBinding(q, jobs, string(q.Driver()))
	var lifecycle runtimehook.DriverLifecycle
	if descriptor.NewLifecycle != nil {
		lifecycle, err = descriptor.NewLifecycle(binding)
		if err != nil {
			return nil, err
		}
		if lifecycle == nil || lifecycle.Binding() != binding || lifecycle.Done() == nil || lifecycle.ShutdownTimeout() <= 0 {
			return nil, fmt.Errorf("driver lifecycle has an invalid resource binding or shutdown contract")
		}
		if ro.workers > 0 {
			lifecycle.SetWorkers(ro.workers)
		}
		if err := lifecycle.ConfigurationError(); err != nil {
			return nil, err
		}
	}
	return &Queue{q: q, jobs: jobs, lifecycle: lifecycle, legacyDirectEnvelope: ro.legacyDirectEnvelope}, nil
}

// attachRuntimeObserver composes constructor and option observers before the job executor is built so every layer shares one sink.
func attachRuntimeObserver(q queueRuntime, observer Observer) Observer {
	switch runtime := q.(type) {
	case *nativeQueueRuntime:
		runtime.common.addObserver(observer)
		return runtime.common.observer()
	case *externalQueueRuntime:
		runtime.common.addObserver(observer)
		return runtime.common.observer()
	default:
		return observer
	}
}

type jobObserverAdapter struct {
	driver           Driver
	resolveQueueName func(string) string
	observer         Observer
}

// Observe converts job facts into the canonical event envelope without exposing the internal engine model to applications.
func (a jobObserverAdapter) Observe(ctx context.Context, event job.Event) {
	queueName := PhysicalQueueName("default", event.Queue)
	if a.resolveQueueName != nil {
		queueName = a.resolveQueueName(event.Queue)
	}
	safeObserve(ctx, a.observer, Event{
		SchemaVersion: event.SchemaVersion,
		EventID:       event.EventID,
		Layer:         eventLayerForKind(EventKind(event.Kind)),
		Kind:          EventKind(event.Kind),
		Driver:        a.driver,
		Queue:         queueName,
		JobType:       event.JobType,
		JobKey:        event.JobKey,
		DispatchID:    event.DispatchID,
		JobID:         event.JobID,
		Attempt:       event.Attempt,
		Duration:      event.Duration,
		Err:           event.Err,
		Time:          event.Time,
	})
}

// NewNull creates a Queue on the null backend.
// @group Constructors
//
// Example: null backend
//
//	q, err := queue.NewNull()
//	if err != nil {
//		return
//	}
//	_ = q
func NewNull(opts ...Option) (*Queue, error) {
	return New(Config{Driver: DriverNull}, opts...)
}

// NewSync creates a Queue on the synchronous in-process backend.
// @group Constructors
//
// Example: sync backend
//
//	q, err := queue.NewSync()
//	if err != nil {
//		return
//	}
//	_ = q
func NewSync(opts ...Option) (*Queue, error) {
	return New(Config{Driver: DriverSync}, opts...)
}

// NewWorkerpool creates a Queue on the in-process workerpool backend.
// @group Constructors
//
// Example: workerpool backend
//
//	q, err := queue.NewWorkerpool()
//	if err != nil {
//		return
//	}
//	_ = q
func NewWorkerpool(opts ...Option) (*Queue, error) {
	return New(Config{Driver: DriverWorkerpool}, opts...)
}

// Register binds a handler for a high-level job type.
// @group Queue
//
// Example: register
//
//	q, err := queue.NewSync()
//	if err != nil {
//		return
//	}
//	type EmailPayload struct {
//		ID int `json:"id"`
//	}
//	q.Register("emails:send", func(ctx context.Context, m queue.Message) error {
//		var payload EmailPayload
//		if err := m.Bind(&payload); err != nil {
//			return err
//		}
//		_ = payload
//		return nil
//	})
func (r *Queue) Register(jobType string, handler func(context.Context, Message) error) {
	if r == nil || handler == nil {
		return
	}
	if r.recorder != nil {
		r.recorder.Register(jobType, handler)
	}
	r.jobs.Register(jobType, func(ctx context.Context, message job.Context) error {
		return handler(ctx, messageFromJob(message))
	})
}

// Driver reports the configured backend driver for the underlying queue runtime.
// @group Queue
//
// Example: driver
//
//	q, err := queue.NewSync()
//	if err != nil {
//		return
//	}
//	fmt.Println(q.Driver())
//	// sync
func (r *Queue) Driver() Driver {
	if r == nil || r.q == nil {
		return ""
	}
	return r.q.Driver()
}

// WithWorkers sets desired worker concurrency before StartWorkers.
// @group Queue
//
// Example: workers
//
//	q, err := queue.NewWorkerpool()
//	if err != nil {
//		return
//	}
//	q.WithWorkers(4) // optional; default: runtime.NumCPU() (min 1)
func (r *Queue) WithWorkers(count int) *Queue {
	if r == nil || r.q == nil {
		return r
	}
	if r.lifecycle != nil {
		r.lifecycle.SetWorkers(count)
	}
	r.q = r.q.Workers(count)
	return r
}

// Dispatch enqueues a job with the supplied context. Direct delivery preserves
// the application type and payload bytes.
// @group Queue
//
// Example: dispatch
//
//	q, err := queue.NewSync()
//	if err != nil {
//		return
//	}
//	q.Register("emails:send", func(ctx context.Context, m queue.Message) error { return nil })
//	if err := q.StartWorkers(context.Background()); err != nil {
//		return
//	}
//	defer q.Shutdown(context.Background())
//	job := queue.NewJob("emails:send").Payload(map[string]any{"id": 1}).OnQueue("default")
//	_, _ = q.Dispatch(context.Background(), job)
func (r *Queue) Dispatch(ctx context.Context, job Job) (DispatchResult, error) {
	if r == nil {
		return DispatchResult{}, fmt.Errorf("runtime is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if r.recorder != nil {
		if err := job.validate(); err != nil {
			return DispatchResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return DispatchResult{}, err
		}
		if job.options.queueName == "" {
			return DispatchResult{}, fmt.Errorf("job queue is required")
		}
		if err := r.recorder.fake.takeFailure(); err != nil {
			return DispatchResult{}, err
		}
		result, err := r.dispatch(ctx, job)
		if err == nil {
			r.recorder.fake.record(job, job.options.queueName, r.recorder, result.DispatchID)
		}
		return result, err
	}
	return r.dispatch(ctx, job)
}

// dispatch keeps both supported wire formats behind one acceptance boundary.
func (r *Queue) dispatch(ctx context.Context, job Job) (DispatchResult, error) {
	if r.legacyDirectEnvelope {
		legacy, legacyErr := toLegacyJob(job)
		if legacyErr != nil {
			return DispatchResult{}, legacyErr
		}
		result, dispatchErr := r.jobs.Dispatch(ctx, legacy)
		return dispatchResultFromJob(result), dispatchErr
	}
	bj, err := toDirectJob(job)
	if err != nil {
		return DispatchResult{}, err
	}
	result, err := r.jobs.DispatchDirect(ctx, bj)
	return dispatchResultFromJob(result), err
}

// toDirectJob freezes the canonical root job as exact application
// bytes, avoiding the legacy envelope payload marshaling boundary.
func toDirectJob(input Job) (job.StoredJob, error) {
	if err := input.validate(); err != nil {
		return job.StoredJob{}, err
	}
	var timeout time.Duration
	if input.options.timeout != nil {
		timeout = *input.options.timeout
	}
	var backoff time.Duration
	if input.options.backoff != nil {
		backoff = *input.options.backoff
	}
	return job.StoredJob{
		Type:    input.Type,
		Payload: input.PayloadBytes(),
		Options: job.JobOptions{
			Queue:     input.options.queueName,
			Delay:     input.options.delay,
			Timeout:   timeout,
			Retry:     optionInt(input.options.maxRetry),
			Backoff:   backoff,
			UniqueFor: input.options.uniqueTTL,
		},
	}, nil
}

// StartWorkers starts worker processing.
// @group Queue
//
// Example: start workers
//
//	q, err := queue.NewWorkerpool()
//	if err != nil {
//		return
//	}
//	_ = q.StartWorkers(context.Background())
func (r *Queue) StartWorkers(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if r.lifecycle != nil {
		if err := r.lifecycle.ConfigurationError(); err != nil {
			return err
		}
	}
	if err := r.q.StartWorkers(ctx); err != nil {
		return err
	}
	return nil
}

// Run starts worker processing, blocks until ctx is canceled, then gracefully shuts down.
// @group Queue
//
// Example: run until canceled
//
//	ctx, cancel := context.WithCancel(context.Background())
//	defer cancel()
//	q, err := queue.NewWorkerpool()
//	if err != nil {
//		return
//	}
//	q.Register("emails:send", func(ctx context.Context, m queue.Message) error { return nil })
//	go func() {
//		time.Sleep(100 * time.Millisecond)
//		cancel()
//	}()
//	_ = q.Run(ctx)
func (r *Queue) Run(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.StartWorkers(ctx); err != nil {
		if r.lifecycle != nil {
			shutdown, cancel := context.WithTimeout(context.Background(), r.lifecycle.ShutdownTimeout())
			defer cancel()
			return errors.Join(err, r.Shutdown(shutdown))
		}
		return err
	}
	var driverDone <-chan struct{}
	if r.lifecycle != nil {
		driverDone = r.lifecycle.Done()
	}
	select {
	case <-ctx.Done():
	case <-driverDone:
	}
	shutdown := context.Background()
	var cancel context.CancelFunc
	if r.lifecycle != nil {
		shutdown, cancel = context.WithTimeout(shutdown, r.lifecycle.ShutdownTimeout())
		defer cancel()
	}
	var fatal error
	if r.lifecycle != nil {
		fatal = r.lifecycle.Err()
	}
	return errors.Join(fatal, r.Shutdown(shutdown))
}

// Shutdown drains workers and closes underlying resources.
// @group Queue
//
// Example: shutdown
//
//	q, err := queue.NewWorkerpool()
//	if err != nil {
//		return
//	}
//	_ = q.StartWorkers(context.Background())
//	_ = q.Shutdown(context.Background())
func (r *Queue) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if r.lifecycle != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.lifecycle.ShutdownTimeout())
		defer cancel()
	}
	err := r.q.Shutdown(ctx)
	// Report an unobserved asynchronous panic only after a successful drain,
	// so it cannot prevent the runtime from completing shutdown.
	if native, ok := r.q.(*nativeQueueRuntime); err == nil && ok && native.common.observer() == nil {
		if local, ok := native.runtime.(*localQueue); ok && local.driver == DriverSync {
			local.syncWorkMu.Lock()
			err = local.syncPanic
			local.syncWorkMu.Unlock()
		}
	}
	if r.lifecycle != nil {
		return errors.Join(r.lifecycle.ConfigurationError(), err)
	}
	return err
}

// Pause pauses consumption for a queue when supported by the underlying driver.
// See the README "Queue Backends" table for Pause/Resume support and
// docs/backend-guarantees.md (Capability Matrix) for broader backend differences.
// @group Queue
//
// Example: pause queue
//
//	q, err := queue.NewSync()
//	if err != nil {
//		return
//	}
//	if queue.SupportsPause(q) {
//		_ = q.Pause(context.Background(), "default")
//	}
func (r *Queue) Pause(ctx context.Context, queueName string) error {
	if r == nil || r.q == nil {
		return fmt.Errorf("runtime is nil")
	}
	controller, ok := r.q.(QueueController)
	if !ok {
		return ErrPauseUnsupported
	}
	return controller.Pause(ctx, queueName)
}

// Resume resumes consumption for a queue when supported by the underlying driver.
// @group Queue
//
// Example: resume queue
//
//	q, err := queue.NewSync()
//	if err != nil {
//		return
//	}
//	if queue.SupportsPause(q) {
//		_ = q.Resume(context.Background(), "default")
//	}
func (r *Queue) Resume(ctx context.Context, queueName string) error {
	if r == nil || r.q == nil {
		return fmt.Errorf("runtime is nil")
	}
	controller, ok := r.q.(QueueController)
	if !ok {
		return ErrPauseUnsupported
	}
	return controller.Resume(ctx, queueName)
}

// Stats returns a normalized snapshot when supported by the underlying driver.
// @group Queue
//
// Example: stats
//
//	q, err := queue.NewSync()
//	if err != nil {
//		return
//	}
//	if queue.SupportsNativeStats(q) {
//		_, _ = q.Stats(context.Background())
//	}
func (r *Queue) Stats(ctx context.Context) (StatsSnapshot, error) {
	if r == nil || r.q == nil {
		return StatsSnapshot{}, fmt.Errorf("runtime is nil")
	}
	provider, ok := r.q.(StatsProvider)
	if !ok {
		return StatsSnapshot{}, fmt.Errorf("stats provider is not available for driver %q", r.q.Driver())
	}
	return provider.Stats(ctx)
}

// Ready validates queue backend readiness for dispatch/worker operation.
// @group Queue
//
// Example: queue ready
//
//	q, err := queue.NewSync()
//	if err != nil {
//		return
//	}
//	fmt.Println(q.Ready(context.Background()) == nil)
//	// true
func (r *Queue) Ready(ctx context.Context) error {
	if r == nil || r.q == nil {
		return fmt.Errorf("runtime is nil")
	}
	if r.lifecycle != nil {
		if err := r.lifecycle.ConfigurationError(); err != nil {
			return err
		}
	}
	checker, ok := r.q.(interface{ Ready(context.Context) error })
	if !ok {
		return nil
	}
	return checker.Ready(ctx)
}

// toLegacyJob adapts an encoded job for the legacy envelope's JSON marshaling path.
func toLegacyJob(input Job) (job.Job, error) {
	if err := input.validate(); err != nil {
		return job.Job{}, err
	}
	payload := input.PayloadBytes()
	var legacyPayload any
	if payload != nil {
		legacyPayload = json.RawMessage(payload)
	}
	j := job.NewJob(input.Type, legacyPayload)
	if input.options.queueName != "" {
		j = j.OnQueue(input.options.queueName)
	}
	if input.options.delay > 0 {
		j = j.Delay(input.options.delay)
	}
	if input.options.timeout != nil {
		j = j.Timeout(*input.options.timeout)
	}
	if input.options.maxRetry != nil {
		j = j.Retry(*input.options.maxRetry)
	}
	if input.options.backoff != nil {
		j = j.Backoff(*input.options.backoff)
	}
	if input.options.uniqueTTL > 0 {
		j = j.UniqueFor(input.options.uniqueTTL)
	}
	return j, nil
}

// driverSettings freezes typed option provenance for a driver's construction checks.
func (o runtimeOptions) driverSettings() runtimehook.Settings {
	return runtimehook.Settings{
		Clock: o.clock, ClockSupplied: o.clockSupplied,
		Middlewares: middlewaresToJob(o.middlewares), MiddlewareSupplied: o.middlewareSupplied,
		ObserverSupplied: o.observerSupplied, Workers: o.workers, WorkersSupplied: o.workersSupplied,
		HandlerContextDecorator: o.handlerContextDecorator, DecoratorSupplied: o.decoratorSupplied,
		LegacyDirectEnvelope: o.legacyDirectEnvelope, LegacyEnvelopeSupplied: o.legacyEnvelopeSupplied,
	}
}
