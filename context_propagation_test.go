package queue_test

import (
	"context"
	"testing"

	"github.com/goforj/queue"
)

type producerTraceKey struct{}
type workerTraceKey struct{}

type tracePropagator struct{}

// Inject reads only the value selected for transport by the test application.
func (tracePropagator) Inject(ctx context.Context) map[string]string {
	if value, ok := ctx.Value(producerTraceKey{}).(string); ok {
		return map[string]string{"traceparent": value}
	}
	return nil
}

// Extract restores extracted metadata without relying on the producer's context.
func (tracePropagator) Extract(ctx context.Context, carrier map[string]string) context.Context {
	return context.WithValue(ctx, workerTraceKey{}, carrier["traceparent"])
}

// TestContextPropagatorRestoresDeliveryTrace covers both wire routes and worker observations.
func TestContextPropagatorRestoresDeliveryTrace(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []queue.Option
	}{
		{name: "direct"},
		{name: "legacy", opts: []queue.Option{queue.WithLegacyDirectEnvelope()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const trace = "test-trace"
			var handled, observed bool
			options := append(tc.opts, queue.WithContextPropagator(tracePropagator{}), queue.WithObserver(queue.ObserverFunc(func(ctx context.Context, event queue.Event) {
				if event.Kind == queue.EventProcessStarted && ctx.Value(workerTraceKey{}) == trace {
					observed = true
				}
			})))
			q, err := queue.NewSync(options...)
			if err != nil {
				t.Fatal(err)
			}
			q.Register("receipt:send", func(ctx context.Context, message queue.Message) error {
				handled = true
				if ctx.Value(workerTraceKey{}) != trace {
					t.Errorf("worker trace = %v, want %q", ctx.Value(workerTraceKey{}), trace)
				}
				if got := string(message.PayloadBytes()); got != `{"id":"42"}` {
					t.Errorf("payload = %q", got)
				}
				return nil
			})
			if err := q.StartWorkers(t.Context()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = q.Shutdown(context.Background()) })
			ctx := context.WithValue(t.Context(), producerTraceKey{}, trace)
			if _, err := q.Dispatch(ctx, queue.NewJob("receipt:send").Payload([]byte(`{"id":"42"}`))); err != nil {
				t.Fatal(err)
			}
			if !handled || !observed {
				t.Fatalf("handler ran = %v, trace observed = %v", handled, observed)
			}
		})
	}
}
