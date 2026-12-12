package queue_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"goforj.dev/queue"
)

// TestDefinitionDelivery checks mixed deployments using both delivery formats.
func TestDefinitionDelivery(t *testing.T) {
	type invoice struct {
		ID int `json:"id"`
	}
	for name, opts := range map[string][]queue.Option{"direct": nil, "legacy": {queue.WithLegacyDirectEnvelope()}} {
		t.Run(name, func(t *testing.T) {
			q, err := queue.NewSync(opts...)
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			defer q.Shutdown(ctx)
			send := queue.Define[invoice]("billing:send")
			var got []int
			send.Register(q, func(_ context.Context, p invoice) error {
				got = append(got, p.ID)
				return nil
			})
			if err := q.StartWorkers(ctx); err != nil {
				t.Fatal(err)
			}
			var producer queue.Dispatcher = q
			if _, err := producer.Dispatch(ctx, queue.NewJob("billing:send").Payload([]byte(`{"id":1}`))); err != nil {
				t.Fatal(err)
			}
			job := send.New(invoice{2})
			if string(job.PayloadBytes()) != `{"id":2}` {
				t.Fatalf("unexpected JSON %s", job.PayloadBytes())
			}
			if err := send.Enqueue(ctx, producer, invoice{2}); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, []int{1, 2}) {
				t.Fatalf("deliveries %v", got)
			}
		})
	}
}

// TestDefinitionOptions checks that overrides on one job cannot change later deliveries.
func TestDefinitionOptions(t *testing.T) {
	base := queue.Define[string]("send")
	send := base.OnQueue("billing").Retry(3).Timeout(time.Minute).Backoff(time.Second).Delay(time.Hour).UniqueFor(time.Minute)
	job := send.New("a").Retry(1)
	// Drivers can inspect and modify option pointers on a single job.
	*queue.DriverOptions(job).Timeout = 0
	opts := queue.DriverOptions(send.New("b"))
	timeout, retries, backoff := time.Minute, 3, time.Second
	want := queue.DriverJobOptions{
		QueueName: "billing", MaxRetry: &retries, Timeout: &timeout,
		Backoff: &backoff, Delay: time.Hour, UniqueTTL: time.Minute,
	}
	if !reflect.DeepEqual(opts, want) {
		t.Fatalf("defaults %+v, want %+v", opts, want)
	}
	if *queue.DriverOptions(job).MaxRetry != 1 || queue.DriverOptions(base.New("c")).QueueName != "" {
		t.Fatal("definition or job overrides leaked across copies")
	}
	fake := queue.NewFake()
	var producer queue.Dispatcher = fake.Dispatcher()
	if _, err := producer.Dispatch(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	fake.AssertDispatchedOn(t, "billing", send.Name())
	for _, invalid := range []queue.Job{
		base.Retry(-1).New(""),
		base.Timeout(-1).New(""),
		base.Delay(-1).New(""),
		base.Backoff(-1).New(""),
		base.UniqueFor(-1).New(""),
		queue.Define[chan int]("bad").New(make(chan int)),
	} {
		if _, err := producer.Dispatch(t.Context(), invalid); err == nil {
			t.Fatalf("accepted invalid job %+v", invalid)
		}
	}
	fake.AssertCount(t, 1)
}

// TestHandleErrors verifies that decoding failures skip business logic and handler errors keep their identity.
func TestHandleErrors(t *testing.T) {
	rejected := errors.New("rejected")
	calls := 0
	handle := queue.Handle(func(ctx context.Context, s string) error {
		calls++
		if ctx != t.Context() || s != "hello" {
			t.Fatal("lost context or payload")
		}
		return rejected
	})
	var syntax *json.SyntaxError
	if err := handle(t.Context(), queue.NewMessage("send", []byte("!"))); !errors.As(err, &syntax) || calls != 0 {
		t.Fatalf("decode error %v, calls %d", err, calls)
	}
	if err := handle(t.Context(), queue.NewMessage("send", queue.Define[string]("send").New("hello").PayloadBytes())); err != rejected || calls != 1 {
		t.Fatalf("handler error %v, calls %d", err, calls)
	}
}

// TestDefinitionBytes checks that binary values survive JSON delivery without changing raw jobs.
func TestDefinitionBytes(t *testing.T) {
	for _, data := range [][]byte{nil, {}, {0, 255}} {
		got, err := queue.Define[[]byte]("send").New(data).PayloadAs[[]byte]()
		if err != nil || !reflect.DeepEqual(got, data) {
			t.Fatalf("round-trip %v: %v", got, err)
		}
	}
}

// TestSyncBeforeStart points callers to activation even when they already registered the job.
func TestSyncBeforeStart(t *testing.T) {
	q, err := queue.NewSync()
	if err != nil {
		t.Fatal(err)
	}
	defer q.Shutdown(t.Context())
	send := queue.Define[string]("send")
	send.Register(q, func(context.Context, string) error {
		t.Fatal("handler ran before activation")
		return nil
	})
	_, err = q.Dispatch(t.Context(), send.New("hello"))
	if err == nil || !strings.Contains(err.Error(), "StartWorkers") {
		t.Fatalf("missing activation hint: %v", err)
	}
}

// TestDefinitionEnqueue checks producer cancellation and encoding before the fake records a job.
func TestDefinitionEnqueue(t *testing.T) {
	fake := queue.NewFake()
	send := queue.Define[string]("send").OnQueue("billing")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := send.Enqueue(ctx, fake.Dispatcher(), "ignored"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled enqueue: %v", err)
	}
	var unsupported *json.UnsupportedTypeError
	if err := queue.Define[chan int]("bad").Enqueue(t.Context(), fake.Dispatcher(), make(chan int)); !errors.As(err, &unsupported) {
		t.Fatalf("invalid payload: %v", err)
	}
	if err := send.Enqueue(t.Context(), fake.Dispatcher(), "receipt"); err != nil {
		t.Fatal(err)
	}
	fake.AssertCount(t, 1)
	fake.AssertDispatchedOn(t, "billing", send.Name())
	if got, err := fake.Records()[0].Job.PayloadAs[string](); err != nil || got != "receipt" {
		t.Fatalf("payload %q, error %v", got, err)
	}
}

// TestDefinitionAsDependency verifies that a copied definition and its method value retain routing.
func TestDefinitionAsDependency(t *testing.T) {
	fake := queue.NewFake()
	send := queue.Define[string]("send").OnQueue("billing")
	produce := func(job queue.Definition[string]) error {
		return job.Enqueue(t.Context(), fake.Dispatcher(), "first")
	}
	if err := produce(send); err != nil {
		t.Fatal(err)
	}
	enqueue := send.Enqueue
	var deliver func(context.Context, string) error = send.Sender(fake.Dispatcher())
	send = send.OnQueue("other")
	if err := enqueue(t.Context(), fake.Dispatcher(), "second"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := deliver(ctx, "canceled"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled delivery: %v", err)
	}
	if err := deliver(t.Context(), "third"); err != nil {
		t.Fatal(err)
	}
	fake.AssertCount(t, 3)
	for _, record := range fake.Records() {
		if record.Queue != "billing" || record.Job.Type != "send" {
			t.Fatalf("unexpected routing %+v", record)
		}
	}
}

// recordingProducer represents an adapter that trusts the typed producer to validate its input.
type recordingProducer struct{ calls int }

// Dispatch counts submissions without consulting driver internals.
func (p *recordingProducer) Dispatch(context.Context, queue.Job) (queue.DispatchResult, error) {
	p.calls++
	return queue.DispatchResult{}, nil
}

// TestDefinitionRejectsInvalidSubmissions prevents empty messages from reaching custom producers.
func TestDefinitionRejectsInvalidSubmissions(t *testing.T) {
	p := new(recordingProducer)
	send := queue.Define[any]("send")
	for _, err := range []error{
		send.Sender(p)(t.Context(), make(chan int)),
		send.Retry(-1).Enqueue(t.Context(), p, "hello"),
		queue.Define[string]("").Enqueue(t.Context(), p, "hello"),
	} {
		if err == nil {
			t.Fatal("invalid job succeeded")
		}
	}
	if p.calls != 0 {
		t.Fatal("a rejected job reached the producer")
	}
}
