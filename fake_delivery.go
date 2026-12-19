package queue

import (
	"context"
	"fmt"
	"testing"
)

// fakeDelivery keeps replay state private so Records remains a value snapshot.
type fakeDelivery struct {
	DispatchRecord
	owner    *fakeRegistrar
	id       string
	attempts int
}

// fakeRegistrar scopes handlers to one queue handle, even for identical job names.
type fakeRegistrar struct {
	fake     *FakeQueue
	handlers map[string]func(context.Context, Message) error
}

// Queue creates a null queue that records accepted jobs and supports explicit Run calls.
// Each handle keeps its own registrations. No workers start.
// @group Testing
//
// Example: record a dispatch through a queue handle
//
//	jobs := queue.NewFake()
//	billing, err := jobs.Queue("billing")
//	if err != nil {
//		t.Fatal(err)
//	}
//	invoice := queue.Define[int]("invoice").OnQueue("billing")
//	if err := invoice.Enqueue(t.Context(), billing, 42); err != nil {
//		t.Fatal(err)
//	}
//	jobs.AssertDispatchedOn(t, "billing", "invoice")
func (f *FakeQueue) Queue(name string, opts ...Option) (*Queue, error) {
	q, err := New(Config{Driver: DriverNull, DefaultQueue: name}, opts...)
	if err == nil {
		q.recorder = &fakeRegistrar{fake: f, handlers: make(map[string]func(context.Context, Message) error)}
	}
	return q, err
}

// Registrar binds handlers for jobs submitted directly to the fake or its Dispatcher.
// @group Testing
//
// Example: register a typed handler without a worker
//
//	jobs := queue.NewFake()
//	invoice := queue.Define[int]("invoice")
//	var handled int
//	invoice.Register(jobs.Registrar(), func(_ context.Context, id int) error {
//		handled = id
//		return nil
//	})
//	if err := invoice.Enqueue(t.Context(), jobs.Dispatcher(), 42); err != nil {
//		t.Fatal(err)
//	}
//	if err := jobs.Run(t.Context(), 0); err != nil {
//		t.Fatal(err)
//	}
//	if handled != 42 {
//		t.Fatalf("handled invoice %d, want 42", handled)
//	}
func (f *FakeQueue) Registrar() Registrar { return &fakeRegistrar{fake: f, handlers: f.state.handlers} }

// Register uses the same lock as Run so handlers can be replaced between attempts.
func (r *fakeRegistrar) Register(name string, fn func(context.Context, Message) error) {
	r.fake.state.mu.Lock()
	defer r.fake.state.mu.Unlock()
	r.handlers[name] = fn
}

// FailNext rejects the next valid dispatch without recording it. Failures apply in order.
// @group Testing
//
// Example: reject one enqueue
//
//	jobs := queue.NewFake()
//	offline := errors.New("offline")
//	jobs.FailNext(offline)
//	invoice := queue.Define[int]("invoice")
//	err := invoice.Enqueue(t.Context(), jobs.Dispatcher(), 42)
//	if !errors.Is(err, offline) {
//		t.Fatalf("enqueue = %v, want offline", err)
//	}
//	jobs.AssertNothingDispatched(t)
func (f *FakeQueue) FailNext(err error) {
	if err == nil {
		return
	}
	f.state.mu.Lock()
	defer f.state.mu.Unlock()
	f.state.failures = append(f.state.failures, err)
}

// takeFailure consumes a failure only after validation and cancellation checks.
func (f *FakeQueue) takeFailure() error {
	f.state.mu.Lock()
	defer f.state.mu.Unlock()
	if len(f.state.failures) == 0 {
		return nil
	}
	err := f.state.failures[0]
	f.state.failures[0] = nil
	f.state.failures = f.state.failures[1:]
	return err
}

// record snapshots successful submissions without checking cancellation again.
func (f *FakeQueue) record(job Job, name string, owner *fakeRegistrar, id string) {
	if job.options.queueName != "" {
		name = job.options.queueName
	}
	f.state.mu.Lock()
	defer f.state.mu.Unlock()
	f.state.records = append(f.state.records, fakeDelivery{DispatchRecord: DispatchRecord{Job: cloneJob(job), Queue: name}, owner: owner, id: id})
}

// Run calls the handler for one zero-based record synchronously. Each call is one
// attempt, without middleware, delay or automatic retries. Records remain available.
// @group Testing
//
// Example: retry the same recorded job
//
//	jobs := queue.NewFake()
//	offline := errors.New("offline")
//	jobs.Registrar().Register("invoice", func(_ context.Context, msg queue.Message) error {
//		if msg.Attempt == 1 {
//			return offline
//		}
//		return nil
//	})
//	if err := jobs.Dispatch(t.Context(), queue.NewJob("invoice")); err != nil {
//		t.Fatal(err)
//	}
//	if err := jobs.Run(t.Context(), 0); !errors.Is(err, offline) {
//		t.Fatalf("first attempt = %v, want offline", err)
//	}
//	if err := jobs.Run(t.Context(), 0); err != nil {
//		t.Fatal(err)
//	}
//	jobs.AssertCount(t, 1)
func (f *FakeQueue) Run(ctx context.Context, index int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.state.mu.Lock()
	if index < 0 || index >= len(f.state.records) {
		f.state.mu.Unlock()
		return fmt.Errorf("queue: no record at index %d", index)
	}
	entry := &f.state.records[index]
	handlers := f.state.handlers
	if entry.owner != nil {
		handlers = entry.owner.handlers
	}
	handler := handlers[entry.Job.Type]
	if handler == nil {
		f.state.mu.Unlock()
		return fmt.Errorf("queue: no handler for record %d", index)
	}
	entry.attempts++
	record := *entry
	f.state.mu.Unlock()
	msg := NewMessage(record.Job.Type, record.Job.payload)
	meta := DriverMetadata(record.Job)
	msg.DispatchID, msg.JobID, msg.SchemaVersion, msg.Attempt = meta.DispatchID, meta.JobID, meta.SchemaVersion, record.attempts
	if record.id != "" {
		msg.DispatchID = record.id
	}
	return handler(ctx, msg)
}

// RequirePayload returns the only matching job's decoded payload. A queue on the
// definition limits the match to that queue. Diagnostics omit payload contents.
// @group Testing
//
// Example: check the invoice ID with its job definition
//
//	jobs := queue.NewFake()
//	invoice := queue.Define[int]("invoice").OnQueue("billing")
//	if err := invoice.Enqueue(t.Context(), jobs.Dispatcher(), 42); err != nil {
//		t.Fatal(err)
//	}
//	if id := jobs.RequirePayload(t, invoice); id != 42 {
//		t.Fatalf("invoice ID = %d, want 42", id)
//	}
func (f *FakeQueue) RequirePayload[T any](t testing.TB, def Definition[T]) T {
	t.Helper()
	var selected Job
	count := 0
	for _, r := range f.Records() {
		if r.Job.Type == def.Name() && (def.job.options.queueName == "" || def.job.options.queueName == r.Queue) {
			selected = r.Job
			count++
		}
	}
	if count != 1 {
		t.Fatalf("queue: found %d jobs of type %q, want 1", count, def.Name())
		var zero T
		return zero
	}
	payload, err := selected.PayloadAs[T]()
	if err != nil {
		t.Fatalf("queue: cannot decode payload for %q", def.Name())
	}
	return payload
}
