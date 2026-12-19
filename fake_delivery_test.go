package queue_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"goforj.dev/queue"
)

// TestControlledDelivery checks validation, explicit retries and dispatch from handlers.
func TestControlledDelivery(t *testing.T) {
	fake := queue.NewFake()
	ctx := t.Context()
	job := queue.Define[int]("invoice")
	offline := errors.New("offline")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	fake.FailNext(nil)
	fake.FailNext(offline)
	if fake.Dispatch(ctx, queue.NewJob("")) == nil || !errors.Is(fake.Dispatch(canceled, job.New(1)), context.Canceled) {
		t.Fatal("accepted invalid job")
	}
	if err := job.Enqueue(ctx, fake.Dispatcher(), 1); !errors.Is(err, offline) || len(fake.Records()) != 0 {
		t.Fatal(err)
	}
	if err := job.Enqueue(ctx, fake.Dispatcher(), 42); err != nil {
		t.Fatal(err)
	}
	if fake.RequirePayload(t, job) != 42 || fake.Run(ctx, -1) == nil || fake.Run(ctx, 1) == nil || fake.Run(ctx, 0) == nil {
		t.Fatal("unexpected recording or missing handler")
	}
	var attempts int
	fake.Registrar().Register(job.Name(), func(ctx context.Context, m queue.Message) error {
		attempts++
		if m.Attempt != attempts {
			t.Fatal(m.Attempt)
		}
		if attempts == 1 {
			return offline
		}
		return fake.Dispatch(ctx, queue.NewJob("receipt"))
	})
	if !errors.Is(fake.Run(canceled, 0), context.Canceled) || !errors.Is(fake.Run(nil, 0), offline) || fake.Run(ctx, 0) != nil || len(fake.Records()) != 2 {
		t.Fatal("unexpected attempts", attempts)
	}
	fake.FailNext(offline)
	fake.Reset()
	if fake.Run(ctx, 0) == nil || fake.Dispatch(ctx, job.New(1)) != nil {
		t.Fatal("reset kept state")
	}
}

// TestRecordingQueues checks that two handles can register the same job independently.
func TestRecordingQueues(t *testing.T) {
	fake := queue.NewFake()
	def := queue.Define[int]("invoice")
	for i, name := range []string{"billing", "critical"} {
		q, err := fake.Queue(name)
		if err != nil {
			t.Fatal(err)
		}
		def.Register(q, func(ctx context.Context, value int) error {
			if value != i {
				t.Fatalf("got %d on %s", value, name)
			}
			return nil
		})
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		failed := errors.New("failed")
		fake.FailNext(failed)
		if _, err := q.Dispatch(t.Context(), queue.NewJob("")); err == nil {
			t.Fatal("invalid job")
		}
		if _, err := q.Dispatch(canceled, def.New(i)); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := def.Enqueue(t.Context(), q, i); err == nil || errors.Is(err, failed) {
			t.Fatal("missing queue consumed failure")
		}
		if err := def.OnQueue(name).Enqueue(t.Context(), q, i); !errors.Is(err, failed) {
			t.Fatal(err)
		}
		if err := def.OnQueue(name).Enqueue(t.Context(), q, i); err != nil {
			t.Fatal(err)
		}
		if got := fake.RequirePayload(t, def.OnQueue(name)); got != i {
			t.Fatal(got)
		}
	}
	for i := range 2 {
		if err := fake.Run(t.Context(), i); err != nil {
			t.Fatal(err)
		}
	}
}

// payloadFailure captures diagnostics while allowing the parent test to continue.
type payloadFailure struct {
	testing.TB
	text string
}

// Fatalf intercepts assertion failures for redaction checks.
func (p *payloadFailure) Fatalf(format string, args ...any) { p.text = fmt.Sprintf(format, args...) }

// TestPayloadFailures rejects ambiguous matches and incompatible payloads.
func TestPayloadFailures(t *testing.T) {
	fake := queue.NewFake()
	for _, want := range []string{"found 0", "cannot decode", "found 2"} {
		report := &payloadFailure{TB: t}
		fake.RequirePayload(report, queue.Define[int]("invoice"))
		if !strings.Contains(report.text, want) || strings.Contains(report.text, "secret") {
			t.Fatal(report.text)
		}
		if err := fake.Dispatch(t.Context(), queue.NewJob("invoice").Payload("secret")); err != nil {
			t.Fatal(err)
		}
	}
}

// TestConcurrentFakeDelivery checks recording and replay during concurrent appends.
func TestConcurrentFakeDelivery(t *testing.T) {
	f := queue.NewFake()
	d := queue.Define[int]("invoice")
	d.Register(f.Registrar(), func(context.Context, int) error { return nil })
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			if err := d.Enqueue(t.Context(), f.Dispatcher(), i); err != nil {
				t.Error(err)
			}
			if err := f.Run(t.Context(), 0); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(f.Records()) != 32 {
		t.Fatal("lost dispatches")
	}
}

// TestQueueAcceptance records the runtime dispatch ID and omits rejected duplicates.
func TestQueueAcceptance(t *testing.T) {
	f := queue.NewFake()
	q, err := f.Queue("default")
	if err != nil {
		t.Fatal(err)
	}
	job := queue.NewJob("invoice").OnQueue("default").UniqueFor(time.Minute)
	result, err := q.Dispatch(t.Context(), job)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Dispatch(t.Context(), job); !errors.Is(err, queue.ErrDuplicate) {
		t.Fatal(err)
	}
	f.AssertCount(t, 1)
	q.Register("invoice", func(ctx context.Context, m queue.Message) error {
		if m.DispatchID != result.DispatchID || m.Attempt != 1 {
			t.Fatal("missing dispatch metadata")
		}
		return nil
	})
	if err := f.Run(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
}
