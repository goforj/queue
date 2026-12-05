//go:build integration

package root_test

import (
	"context"
	"testing"
	"time"

	"github.com/goforj/queue"
	"github.com/goforj/queue/driver/redisqueue"
	"github.com/goforj/queue/integration/testenv"
	"github.com/goforj/queue/queueconfig"
)

type sentTraceKey struct{}
type receivedTraceKey struct{}

type redisTracePropagator struct{}

// Inject supplies the producer's trace identity to the transport.
func (redisTracePropagator) Inject(ctx context.Context) map[string]string {
	if trace, ok := ctx.Value(sentTraceKey{}).(string); ok {
		return map[string]string{"traceparent": trace}
	}
	return nil
}

// Extract restores the trace on the receiving worker.
func (redisTracePropagator) Extract(ctx context.Context, carrier map[string]string) context.Context {
	return context.WithValue(ctx, receivedTraceKey{}, carrier["traceparent"])
}

// TestRedisTracePropagation verifies both wire formats on independent producer and worker runtimes.
func TestRedisTracePropagation(t *testing.T) {
	if !integrationBackendEnabled(testenv.BackendRedis) {
		t.Skip("redis integration backend not selected")
	}
	ensureRedis(t)
	for _, tc := range []struct {
		name string
		opts []queue.Option
	}{
		{name: "direct"},
		{name: "legacy", opts: []queue.Option{queue.WithLegacyDirectEnvelope()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const traceID = "receipt-trace"
			opts := append(tc.opts, queue.WithContextPropagator(redisTracePropagator{}), queue.WithWorkers(1))
			name := "trace-" + tc.name
			cfg := redisqueue.Config{
				Addr:             integrationRedis.addr,
				DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: name},
			}
			producer, err := redisqueue.NewWithConfig(cfg, opts...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = producer.Shutdown(context.Background()) })
			observed := make(chan any, 1)
			cfg.Observer = queue.ObserverFunc(func(ctx context.Context, event queue.Event) {
				if event.Kind == queue.EventProcessStarted {
					select {
					case observed <- ctx.Value(receivedTraceKey{}):
					default:
					}
				}
			})
			worker, err := redisqueue.NewWithConfig(cfg, opts...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = worker.Shutdown(context.Background()) })
			handled := make(chan any, 1)
			worker.Register("receipt:send", func(ctx context.Context, message queue.Message) error {
				if string(message.PayloadBytes()) != `{"id":"42"}` {
					t.Errorf("payload = %q", message.PayloadBytes())
				}
				handled <- ctx.Value(receivedTraceKey{})
				return nil
			})
			if err := worker.StartWorkers(t.Context()); err != nil {
				t.Fatal(err)
			}
			ctx := context.WithValue(t.Context(), sentTraceKey{}, traceID)
			if _, err := producer.Dispatch(ctx, queue.NewJob("receipt:send").Payload([]byte(`{"id":"42"}`)).OnQueue(name)); err != nil {
				t.Fatal(err)
			}
			for _, trace := range []<-chan any{handled, observed} {
				select {
				case got := <-trace:
					if got != traceID {
						t.Fatalf("worker trace = %v, want %q", got, traceID)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("delivery did not arrive")
				}
			}
		})
	}
}
