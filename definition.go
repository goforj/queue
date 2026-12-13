package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Dispatcher submits a job through the caller's queue or routing manager.
// @group Queue
type Dispatcher interface {
	Dispatch(context.Context, Job) (DispatchResult, error)
}

// Dispatcher exposes the recording fake through the same contract as Queue.
// @group Testing
func (f *FakeQueue) Dispatcher() Dispatcher { return fakeDispatcher{f} }

// fakeDispatcher preserves the existing single-error FakeQueue.Dispatch API.
type fakeDispatcher struct{ fake *FakeQueue }

// Dispatch records a job without assigning a runtime dispatch ID.
func (d fakeDispatcher) Dispatch(ctx context.Context, job Job) (DispatchResult, error) {
	return DispatchResult{}, d.fake.Dispatch(ctx, job)
}

// Registrar binds handlers to job names on a queue or a group of queues.
// @group Queue
type Registrar interface {
	Register(string, func(context.Context, Message) error)
}

// Handle decodes a JSON payload before calling the handler. Register a Message
// handler directly when the handler needs delivery metadata or raw bytes.
// @group Queue
func Handle[T any](handler func(context.Context, T) error) func(context.Context, Message) error {
	return func(ctx context.Context, msg Message) error {
		payload, err := msg.PayloadAs[T]()
		if err != nil {
			return fmt.Errorf("decode job payload: %w", err)
		}
		return handler(ctx, payload)
	}
}

// Definition pairs a stable job name with its JSON payload type and delivery defaults.
// @group Job
type Definition[T any] struct {
	job Job
}

// Define creates a reusable job definition. Keep the name stable across deployments
// so workers can process jobs that previous versions submitted.
// @group Job
func Define[T any](name string) Definition[T] {
	return Definition[T]{job: NewJob(name)}
}

// Name returns the job type used for registration and fake assertions.
// @group Job
func (d Definition[T]) Name() string { return d.job.Type }

// Register binds a handler with the same payload type that New accepts.
// @group Job
func (d Definition[T]) Register(r Registrar, handler func(context.Context, T) error) {
	r.Register(d.Name(), Handle(handler))
}

// Enqueue submits a typed payload with this definition's delivery defaults.
// Use New when a single delivery needs different options or a dispatch ID.
// @group Job
func (d Definition[T]) Enqueue(ctx context.Context, q Dispatcher, payload T) error {
	job := d.New(payload)
	// Custom producers cannot inspect the private build error.
	if err := job.validate(); err != nil {
		return err
	}
	_, err := q.Dispatch(ctx, job)
	return err
}

// Sender submits one typed payload with the caller's context.
// @group Job
type Sender[T any] func(context.Context, T) error

// Sender binds the destination once so consumers only need a typed function.
// The caller supplies a fresh context for each delivery.
// @group Job
func (d Definition[T]) Sender(q Dispatcher) Sender[T] {
	return func(ctx context.Context, payload T) error {
		return d.Enqueue(ctx, q, payload)
	}
}

// New encodes the payload as JSON, including strings and byte slices.
// Enqueue and Dispatch report encoding failures.
// @group Job
func (d Definition[T]) New(payload T) Job {
	job := cloneJob(d.job)
	data, err := json.Marshal(payload)
	if err != nil {
		return job.withBuildErr(err)
	}
	job.payload = data
	return job
}

// OnQueue returns a copy with a different target queue.
// @group Job
func (d Definition[T]) OnQueue(name string) Definition[T] {
	d.job = d.job.OnQueue(name)
	return d
}

// Retry returns a copy with a different retry limit.
// @group Job
func (d Definition[T]) Retry(retries int) Definition[T] {
	d.job = d.job.Retry(retries)
	return d
}

// Timeout returns a copy with a different execution timeout.
// @group Job
func (d Definition[T]) Timeout(timeout time.Duration) Definition[T] {
	d.job = d.job.Timeout(timeout)
	return d
}

// Backoff returns a copy with a different retry interval.
// @group Job
func (d Definition[T]) Backoff(interval time.Duration) Definition[T] {
	d.job = d.job.Backoff(interval)
	return d
}

// Delay returns a copy with a different initial delay.
// @group Job
func (d Definition[T]) Delay(delay time.Duration) Definition[T] {
	d.job = d.job.Delay(delay)
	return d
}

// UniqueFor returns a copy with a different deduplication window.
// @group Job
func (d Definition[T]) UniqueFor(ttl time.Duration) Definition[T] {
	d.job = d.job.UniqueFor(ttl)
	return d
}
