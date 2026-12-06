package job

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/goforj/queue/busruntime"
)

type jobsTestMiddleware func(context.Context, Context, Next) error

// Handle adapts test middleware without involving the public queue package.
func (m jobsTestMiddleware) Handle(ctx context.Context, message Context, next Next) error {
	return m(ctx, message, next)
}

// TestJobsRunDirectAndLegacy verifies ordinary job delivery through both wire formats.
func TestJobsRunDirectAndLegacy(t *testing.T) {
	for _, direct := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "direct"}[direct], func(t *testing.T) {
			transport := newDirectTestRuntime()
			fixed := time.Unix(42, 0)
			var events []Event
			var middlewareCalls int
			middlewares := []Middleware{nil, jobsTestMiddleware(func(ctx context.Context, message Context, next Next) error {
				middlewareCalls++
				return next(ctx, message)
			})}
			jobs, err := NewJobs(transport, JobConfig{
				Clock: func() time.Time { return fixed },
				Observer: ObserverFunc(func(_ context.Context, event Event) {
					events = append(events, event)
				}),
				Middlewares: middlewares,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(transport.handlers) != 1 || transport.handlers[DirectDeliveryType] == nil {
				t.Fatalf("constructor registered unexpected routes: %v", reflect.ValueOf(transport.handlers).MapKeys())
			}
			// Configuration owns its slice even if the caller reuses the input.
			middlewares[1] = nil
			var message Context
			jobs.Register("reports:build", func(_ context.Context, received Context) error {
				message = received
				return nil
			})
			if err := jobs.StartWorkers(t.Context()); err != nil {
				t.Fatal(err)
			}
			var result DispatchResult
			if direct {
				result, err = jobs.DispatchDirect(t.Context(), StoredJob{Type: "reports:build", Payload: []byte(`{"id":42}`)})
			} else {
				result, err = jobs.Dispatch(t.Context(), NewJob("reports:build", map[string]int{"id": 42}))
			}
			if err != nil {
				t.Fatal(err)
			}
			if middlewareCalls != 1 || result.DispatchID == "" || message.DispatchID != result.DispatchID || message.JobID == "" || string(message.PayloadBytes()) != `{"id":42}` {
				t.Fatalf("shared execution lost middleware, payload or identity: calls=%d result=%+v message=%+v", middlewareCalls, result, message)
			}
			want := []EventKind{EventDispatchStarted, EventJobStarted, EventJobSucceeded, EventDispatchSucceeded}
			var kinds []EventKind
			for _, event := range events {
				kinds = append(kinds, event.Kind)
				if !event.Time.Equal(fixed) {
					t.Fatalf("event clock = %s, want %s", event.Time, fixed)
				}
			}
			if !reflect.DeepEqual(kinds, want) {
				t.Fatalf("events = %v, want %v", kinds, want)
			}
			if err := jobs.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestJobsRejectInvalidTransport checks that construction rejects an invalid delivery runtime.
func TestJobsRejectInvalidTransport(t *testing.T) {
	for _, transport := range []any{nil, struct{}{}} {
		if _, err := NewJobs(transport, JobConfig{}); err == nil {
			t.Fatalf("NewJobs(%T) succeeded", transport)
		}
	}
}

// TestJobsRejectUnsupportedLegacyEnvelopes keeps retired deliveries out of ordinary handlers.
func TestJobsRejectUnsupportedLegacyEnvelopes(t *testing.T) {
	transport := newSyncTestRuntime()
	jobs, err := NewJobs(transport, JobConfig{})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	jobs.Register("reports:build", func(context.Context, Context) error {
		calls++
		return nil
	})

	for _, test := range []struct {
		name, payload string
	}{
		{"unknown version", `{"schema_version":2,"kind":"job","job":{"type":"reports:build"}}`},
		{"retired kind", `{"schema_version":1,"kind":"chain_node","job":{"type":"reports:build"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := []byte(test.payload)
			err := transport.handlers[DirectDeliveryType](t.Context(), testInboundJob{payload: payload})
			if calls != 0 {
				t.Errorf("unsupported deliveries entered the job handler %d times", calls)
			}
			if !busruntime.IsPermanent(err) {
				t.Errorf("legacy delivery error = %v, want permanent rejection", err)
			}
			if got := ResolveDelivery(DirectDeliveryType, payload); got.JobType != DirectDeliveryType {
				t.Errorf("observed type = %q, want physical delivery type", got.JobType)
			}
		})
	}

	legacy := testInboundJob{payload: []byte(`{"schema_version":1,"job":{"type":"reports:build"}}`)}
	if err := transport.handlers[DirectDeliveryType](t.Context(), legacy); err != nil || calls != 1 {
		t.Fatalf("legacy job without a kind ran %d times, error = %v", calls, err)
	}
}
