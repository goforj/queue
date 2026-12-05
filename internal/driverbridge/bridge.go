package driverbridge

import (
	"context"
	"fmt"

	"github.com/goforj/queue"
	"github.com/goforj/queue/internal/observation"
	"github.com/goforj/queue/internal/runtimehook"
)

type queueBackend interface {
	Driver() queue.Driver
	Dispatch(ctx context.Context, job queue.Job) error
	Shutdown(ctx context.Context) error
}

type runtimeQueueBackend interface {
	queueBackend
	Register(jobType string, handler queue.Handler)
	StartWorkers(ctx context.Context) error
	DrainWorkers(ctx context.Context) error
}

type workerBackend interface {
	Register(jobType string, handler queue.Handler)
	StartWorkers(ctx context.Context) error
	Shutdown(ctx context.Context) error
}

type workerContextDecoratorSetter interface {
	SetHandlerContextDecorator(func(context.Context) context.Context)
}

// NewObserverSink creates the shared observer instance that a driver must pass to its producer, worker, and root configuration.
func NewObserverSink(observers ...queue.Observer) queue.Observer {
	if len(observers) == 1 {
		if sink, ok := observers[0].(interface {
			queue.Observer
			Add(func(context.Context, queue.Event))
			HasObservers() bool
		}); ok {
			return sink
		}
	}
	callbacks := make([]func(context.Context, queue.Event), 0, len(observers))
	for _, observer := range observers {
		if observer != nil {
			callbacks = append(callbacks, observer.Observe)
		}
	}
	return observation.NewSink(callbacks...)
}

// NewQueueFromDriver builds a high-level *queue.Queue from a driver backend.
//
// The helper keeps driver modules off the public low-level constructor path while
// the runtime seam is being moved behind internal APIs.
func NewQueueFromDriver(
	cfg queue.Config,
	observer queue.Observer,
	backend any,
	workerFactory func(workers int) (any, error),
	opts ...queue.Option,
) (*queue.Queue, error) {
	return NewQueue(cfg, observer, runtimehook.Descriptor{
		Backend:       backend,
		WorkerFactory: workerFactory,
		WorkflowMode:  runtimehook.WorkflowBuiltIn,
	}, opts...)
}

// NewQueue preserves declared driver capabilities across ordinary backend adaptation.
// Unlike the compatibility constructor, it never infers a workflow mode.
// The caller owns the supplied backend until construction succeeds and must
// clean up its owned resources on error; the bridge never closes borrowed resources.
func NewQueue(cfg queue.Config, observer queue.Observer, descriptor runtimehook.Descriptor, opts ...queue.Option) (*queue.Queue, error) {
	driverBackend, err := adaptQueueBackend(descriptor.Backend)
	if err != nil {
		return nil, err
	}
	if runtimehook.BuildQueueFromDescriptor == nil {
		return nil, fmt.Errorf("queue internal descriptor hook is not registered")
	}
	descriptor.Backend = driverBackend
	descriptor.WorkerFactory = adaptWorkerFactory(descriptor.WorkerFactory)
	rawOpts := make([]any, 0, len(opts))
	for _, opt := range opts {
		rawOpts = append(rawOpts, opt)
	}
	qv, err := runtimehook.BuildQueueFromDescriptor(cfg, NewObserverSink(observer), descriptor, rawOpts)
	if err != nil {
		return nil, err
	}
	q, ok := qv.(*queue.Queue)
	if !ok {
		return nil, fmt.Errorf("queue internal descriptor hook returned %T", qv)
	}
	return q, nil
}

type queueBackendAdapter struct {
	inner queueBackend
}

func (a queueBackendAdapter) Driver() queue.Driver { return a.inner.Driver() }
func (a queueBackendAdapter) Dispatch(ctx context.Context, job queue.Job) error {
	return a.inner.Dispatch(ctx, job)
}
func (a queueBackendAdapter) Shutdown(ctx context.Context) error { return a.inner.Shutdown(ctx) }

// Ready preserves an optional backend readiness contract through the internal bridge.
func (a queueBackendAdapter) Ready(ctx context.Context) error {
	if checker, ok := a.inner.(interface{ Ready(context.Context) error }); ok {
		return checker.Ready(ctx)
	}
	if checker, ok := a.inner.(interface{ Preflight(context.Context) error }); ok {
		return checker.Preflight(ctx)
	}
	return nil
}
func (a queueBackendAdapter) Pause(ctx context.Context, queueName string) error {
	controller, ok := a.inner.(queue.QueueController)
	if !ok {
		return queue.ErrPauseUnsupported
	}
	return controller.Pause(ctx, queueName)
}
func (a queueBackendAdapter) Resume(ctx context.Context, queueName string) error {
	controller, ok := a.inner.(queue.QueueController)
	if !ok {
		return queue.ErrPauseUnsupported
	}
	return controller.Resume(ctx, queueName)
}
func (a queueBackendAdapter) Stats(ctx context.Context) (queue.StatsSnapshot, error) {
	provider, ok := a.inner.(queue.StatsProvider)
	if !ok {
		return queue.StatsSnapshot{}, fmt.Errorf("stats provider is not available for driver %q", a.Driver())
	}
	return provider.Stats(ctx)
}

type runtimeQueueBackendAdapter struct {
	queueBackendAdapter
	inner runtimeQueueBackend
}

func (a runtimeQueueBackendAdapter) Register(jobType string, handler queue.Handler) {
	a.inner.Register(jobType, handler)
}
func (a runtimeQueueBackendAdapter) StartWorkers(ctx context.Context) error {
	return a.inner.StartWorkers(ctx)
}

// DrainWorkers forwards the native backend's worker-drain lifecycle phase.
func (a runtimeQueueBackendAdapter) DrainWorkers(ctx context.Context) error {
	return a.inner.DrainWorkers(ctx)
}
func (a runtimeQueueBackendAdapter) Pause(ctx context.Context, queueName string) error {
	return a.queueBackendAdapter.Pause(ctx, queueName)
}
func (a runtimeQueueBackendAdapter) Resume(ctx context.Context, queueName string) error {
	return a.queueBackendAdapter.Resume(ctx, queueName)
}
func (a runtimeQueueBackendAdapter) Stats(ctx context.Context) (queue.StatsSnapshot, error) {
	return a.queueBackendAdapter.Stats(ctx)
}

type queueBackendAdminAdapter struct {
	queueBackendAdapter
	admin queue.QueueAdmin
}

func (a queueBackendAdminAdapter) ListJobs(ctx context.Context, opts queue.ListJobsOptions) (queue.ListJobsResult, error) {
	return a.admin.ListJobs(ctx, opts)
}
func (a queueBackendAdminAdapter) RetryJob(ctx context.Context, queueName, jobID string) error {
	return a.admin.RetryJob(ctx, queueName, jobID)
}
func (a queueBackendAdminAdapter) CancelJob(ctx context.Context, jobID string) error {
	return a.admin.CancelJob(ctx, jobID)
}
func (a queueBackendAdminAdapter) DeleteJob(ctx context.Context, queueName, jobID string) error {
	return a.admin.DeleteJob(ctx, queueName, jobID)
}
func (a queueBackendAdminAdapter) ClearQueue(ctx context.Context, queueName string) error {
	return a.admin.ClearQueue(ctx, queueName)
}
func (a queueBackendAdminAdapter) History(ctx context.Context, queueName string, window queue.QueueHistoryWindow) ([]queue.QueueHistoryPoint, error) {
	return a.admin.History(ctx, queueName, window)
}

type runtimeQueueBackendAdminAdapter struct {
	runtimeQueueBackendAdapter
	admin queue.QueueAdmin
}

func (a runtimeQueueBackendAdminAdapter) ListJobs(ctx context.Context, opts queue.ListJobsOptions) (queue.ListJobsResult, error) {
	return a.admin.ListJobs(ctx, opts)
}
func (a runtimeQueueBackendAdminAdapter) RetryJob(ctx context.Context, queueName, jobID string) error {
	return a.admin.RetryJob(ctx, queueName, jobID)
}
func (a runtimeQueueBackendAdminAdapter) CancelJob(ctx context.Context, jobID string) error {
	return a.admin.CancelJob(ctx, jobID)
}
func (a runtimeQueueBackendAdminAdapter) DeleteJob(ctx context.Context, queueName, jobID string) error {
	return a.admin.DeleteJob(ctx, queueName, jobID)
}
func (a runtimeQueueBackendAdminAdapter) ClearQueue(ctx context.Context, queueName string) error {
	return a.admin.ClearQueue(ctx, queueName)
}
func (a runtimeQueueBackendAdminAdapter) History(ctx context.Context, queueName string, window queue.QueueHistoryWindow) ([]queue.QueueHistoryPoint, error) {
	return a.admin.History(ctx, queueName, window)
}

type workerBackendAdapter struct {
	inner workerBackend
}

func (a workerBackendAdapter) Register(jobType string, handler queue.Handler) {
	a.inner.Register(jobType, handler)
}
func (a workerBackendAdapter) StartWorkers(ctx context.Context) error {
	return a.inner.StartWorkers(ctx)
}
func (a workerBackendAdapter) Shutdown(ctx context.Context) error { return a.inner.Shutdown(ctx) }
func (a workerBackendAdapter) SetHandlerContextDecorator(fn func(context.Context) context.Context) {
	if setter, ok := a.inner.(workerContextDecoratorSetter); ok {
		setter.SetHandlerContextDecorator(fn)
	}
}

func adaptQueueBackend(v any) (any, error) {
	if v == nil {
		return nil, fmt.Errorf("driver backend is nil")
	}
	if native, ok := v.(runtimeQueueBackend); ok {
		base := runtimeQueueBackendAdapter{
			queueBackendAdapter: queueBackendAdapter{inner: native},
			inner:               native,
		}
		if admin, ok := v.(queue.QueueAdmin); ok {
			return runtimeQueueBackendAdminAdapter{
				runtimeQueueBackendAdapter: base,
				admin:                      admin,
			}, nil
		}
		return base, nil
	}
	if basic, ok := v.(queueBackend); ok {
		base := queueBackendAdapter{inner: basic}
		if admin, ok := v.(queue.QueueAdmin); ok {
			return queueBackendAdminAdapter{
				queueBackendAdapter: base,
				admin:               admin,
			}, nil
		}
		return base, nil
	}
	return nil, fmt.Errorf("unsupported driver backend type %T", v)
}

// SetHandlerContextPreparer forwards optional delivery preparation to the physical worker.
func (a workerBackendAdapter) SetHandlerContextPreparer(fn func(context.Context, queue.Job) context.Context) bool {
	worker, ok := a.inner.(interface {
		SetHandlerContextPreparer(func(context.Context, queue.Job) context.Context)
	})
	if ok {
		worker.SetHandlerContextPreparer(fn)
	}
	return ok
}

func adaptWorkerFactory(fn func(int) (any, error)) runtimehook.WorkerFactory {
	if fn == nil {
		return nil
	}
	return func(workers int) (any, error) {
		v, err := fn(workers)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, nil
		}
		w, ok := v.(workerBackend)
		if !ok {
			return nil, fmt.Errorf("unsupported driver worker backend type %T", v)
		}
		return workerBackendAdapter{inner: w}, nil
	}
}
