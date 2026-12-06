package queue_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goforj/queue"
)

// TestPublicQueueContractNilRegistrationIsNoop verifies nil handlers neither create a delivery target nor replace an established handler.
func TestPublicQueueContractNilRegistrationIsNoop(t *testing.T) {
	tests := []struct {
		name string
		opts []queue.Option
	}{
		{name: "direct delivery"},
		{name: "legacy envelope", opts: []queue.Option{queue.WithLegacyDirectEnvelope()}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			q, err := queue.NewSync(test.opts...)
			if err != nil {
				t.Fatalf("new sync queue: %v", err)
			}
			t.Cleanup(func() {
				if shutdownErr := q.Shutdown(context.Background()); shutdownErr != nil {
					t.Errorf("shutdown: %v", shutdownErr)
				}
			})

			const jobType = "contract:nil-registration"
			q.Register(jobType, nil)
			if err := q.StartWorkers(context.Background()); err != nil {
				t.Fatalf("start workers: %v", err)
			}
			if _, err := q.Dispatch(context.Background(), queue.NewJob(jobType)); err == nil {
				t.Fatal("nil registration created a delivery target")
			} else if message := err.Error(); !strings.Contains(message, "handler") || !strings.Contains(message, "registered") {
				t.Fatalf("nil registration dispatch error = %v, want missing handler", err)
			}

			var calls atomic.Int32
			q.Register(jobType, func(context.Context, queue.Message) error {
				calls.Add(1)
				return nil
			})
			q.Register(jobType, nil)
			if _, err := q.Dispatch(context.Background(), queue.NewJob(jobType)); err != nil {
				t.Fatalf("dispatch after nil replacement: %v", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("handler calls = %d, want 1", calls.Load())
			}
		})
	}
}

// TestPublicQueueContractDirectDispatchPreservesMessageIdentity verifies that the normal facade exposes one application job identity rather than its legacy envelope.
func TestPublicQueueContractDirectDispatchPreservesMessageIdentity(t *testing.T) {
	q, err := queue.NewSync()
	if err != nil {
		t.Fatalf("new sync queue: %v", err)
	}
	t.Cleanup(func() {
		if shutdownErr := q.Shutdown(context.Background()); shutdownErr != nil {
			t.Errorf("shutdown: %v", shutdownErr)
		}
	})

	type payload struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	wantPayload := payload{ID: 42, Name: "facade"}
	var (
		seenMessage queue.Message
		seenPayload payload
	)
	q.Register("contract:direct", func(_ context.Context, message queue.Message) error {
		seenMessage = message
		return message.Bind(&seenPayload)
	})
	if err := q.StartWorkers(context.Background()); err != nil {
		t.Fatalf("start workers: %v", err)
	}

	result, err := q.Dispatch(context.Background(),
		queue.NewJob("contract:direct").
			Payload(wantPayload).
			OnQueue("default"),
	)
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if result.DispatchID == "" {
		t.Fatal("dispatch result must contain an ID")
	}
	if seenPayload != wantPayload {
		t.Fatalf("handler payload = %+v, want %+v", seenPayload, wantPayload)
	}
	if seenMessage.SchemaVersion == 0 {
		t.Fatal("message schema version must be populated")
	}
	if seenMessage.JobType != "contract:direct" {
		t.Fatalf("message job type = %q, want %q", seenMessage.JobType, "contract:direct")
	}
	if seenMessage.DispatchID != result.DispatchID {
		t.Fatalf("message dispatch ID = %q, want %q", seenMessage.DispatchID, result.DispatchID)
	}
	if seenMessage.JobID == "" {
		t.Fatal("message job ID must be populated")
	}

}

// TestPublicQueueContractRetryEventuallySucceeds verifies retry policy remains effective when dispatched through the job facade.
func TestPublicQueueContractRetryEventuallySucceeds(t *testing.T) {
	var (
		attempts atomic.Int32
		messages []queue.Message
	)
	q, err := queue.NewSync()
	if err != nil {
		t.Fatalf("new sync queue: %v", err)
	}
	t.Cleanup(func() {
		if shutdownErr := q.Shutdown(context.Background()); shutdownErr != nil {
			t.Errorf("shutdown: %v", shutdownErr)
		}
	})
	q.Register("contract:retry", func(_ context.Context, message queue.Message) error {
		messages = append(messages, message)
		if attempts.Add(1) < 3 {
			return errors.New("transient contract failure")
		}
		return nil
	})
	if err := q.StartWorkers(context.Background()); err != nil {
		t.Fatalf("start workers: %v", err)
	}

	result, err := q.Dispatch(context.Background(), queue.NewJob("contract:retry").OnQueue("default").Retry(2))
	if err != nil {
		t.Fatalf("dispatch retrying job: %v", err)
	}
	if attempts.Load() != 3 || len(messages) != 3 {
		t.Fatalf("retry handler calls = %d/%d, want 3", attempts.Load(), len(messages))
	}
	for index, message := range messages {
		if message.DispatchID != result.DispatchID || message.JobID == "" {
			t.Fatalf("retry message %d has incomplete identity: %+v", index, message)
		}
		if message.JobID != messages[0].JobID {
			t.Fatalf("retry message %d job ID = %q, want stable ID %q", index, message.JobID, messages[0].JobID)
		}
	}
}

// TestPublicQueueContractUniqueValidationReachesFacade verifies invalid deduplication policy cannot be hidden by the legacy envelope.
func TestPublicQueueContractUniqueValidationReachesFacade(t *testing.T) {
	q, err := queue.NewSync()
	if err != nil {
		t.Fatalf("new sync queue: %v", err)
	}
	var calls atomic.Int32
	q.Register("contract:unique", func(context.Context, queue.Message) error {
		calls.Add(1)
		return nil
	})
	if err := q.StartWorkers(context.Background()); err != nil {
		t.Fatalf("start workers: %v", err)
	}
	t.Cleanup(func() {
		if shutdownErr := q.Shutdown(context.Background()); shutdownErr != nil {
			t.Errorf("shutdown: %v", shutdownErr)
		}
	})

	if _, err := q.Dispatch(context.Background(), queue.NewJob("contract:unique").UniqueFor(-time.Second)); err == nil {
		t.Fatal("negative uniqueness TTL must fail public dispatch")
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid unique job executed %d times", calls.Load())
	}
}

// TestPublicQueueContractUniqueUsesLogicalJob verifies random dispatch correlation IDs cannot bypass deduplication.
func TestPublicQueueContractUniqueUsesLogicalJob(t *testing.T) {
	q, err := queue.NewSync()
	if err != nil {
		t.Fatalf("new sync queue: %v", err)
	}
	q.Register("contract:logical-unique", func(context.Context, queue.Message) error { return nil })
	if err := q.StartWorkers(context.Background()); err != nil {
		t.Fatalf("start workers: %v", err)
	}
	t.Cleanup(func() {
		if shutdownErr := q.Shutdown(context.Background()); shutdownErr != nil {
			t.Errorf("shutdown: %v", shutdownErr)
		}
	})

	job := queue.NewJob("contract:logical-unique").
		Payload(map[string]int{"account_id": 42}).
		OnQueue("critical").
		UniqueFor(time.Minute)
	if _, err := q.Dispatch(context.Background(), job); err != nil {
		t.Fatalf("first dispatch: %v", err)
	}
	if _, err := q.Dispatch(context.Background(), job); !errors.Is(err, queue.ErrDuplicate) {
		t.Fatalf("second dispatch error = %v, want ErrDuplicate", err)
	}
}

// TestPublicQueueContractObserverSpansEveryLayer verifies one exported observer receives queue, worker, and job facts.
func TestPublicQueueContractObserverSpansEveryLayer(t *testing.T) {
	var (
		eventsMu sync.Mutex
		events   []queue.Event
	)
	observer := queue.ObserverFunc(func(_ context.Context, event queue.Event) {
		eventsMu.Lock()
		events = append(events, event)
		eventsMu.Unlock()
	})
	q, err := queue.NewSync(queue.WithObserver(observer))
	if err != nil {
		t.Fatalf("new observed sync queue: %v", err)
	}
	q.Register("contract:observed", func(context.Context, queue.Message) error { return nil })
	if err := q.StartWorkers(context.Background()); err != nil {
		t.Fatalf("start workers: %v", err)
	}
	t.Cleanup(func() {
		if shutdownErr := q.Shutdown(context.Background()); shutdownErr != nil {
			t.Errorf("shutdown: %v", shutdownErr)
		}
	})

	result, err := q.Dispatch(context.Background(), queue.NewJob("contract:observed").OnQueue("default"))
	if err != nil {
		t.Fatalf("dispatch observed job: %v", err)
	}
	eventsMu.Lock()
	snapshot := append([]queue.Event(nil), events...)
	eventsMu.Unlock()

	required := map[queue.EventKind]queue.EventLayer{
		queue.EventDispatchStarted:   queue.EventLayerQueue,
		queue.EventEnqueueAccepted:   queue.EventLayerQueue,
		queue.EventProcessStarted:    queue.EventLayerWorker,
		queue.EventJobStarted:        queue.EventLayerJob,
		queue.EventProcessSucceeded:  queue.EventLayerWorker,
		queue.EventJobSucceeded:      queue.EventLayerJob,
		queue.EventDispatchSucceeded: queue.EventLayerQueue,
	}
	var correlatedJobID string
	var correlatedJobKey string
	for kind, wantLayer := range required {
		var found *queue.Event
		for index := range snapshot {
			if snapshot[index].Kind == kind {
				found = &snapshot[index]
				break
			}
		}
		if found == nil {
			t.Errorf("observer did not receive %q: %+v", kind, snapshot)
			continue
		}
		if found.Layer != wantLayer {
			t.Errorf("%q layer = %q, want %q", kind, found.Layer, wantLayer)
		}
		if found.SchemaVersion == 0 || found.EventID == "" || found.Time.IsZero() {
			t.Errorf("%q event envelope is incomplete: %+v", kind, *found)
		}
		if found.JobType != "contract:observed" {
			t.Errorf("%q job type = %q, want %q", kind, found.JobType, "contract:observed")
		}
		if found.Queue != "default" {
			t.Errorf("%q queue = %q, want default", kind, found.Queue)
		}
		if found.JobKey == "" {
			t.Errorf("%q job key is empty", kind)
		} else if correlatedJobKey == "" {
			correlatedJobKey = found.JobKey
		} else if found.JobKey != correlatedJobKey {
			t.Errorf("%q job key = %q, want shared key %q", kind, found.JobKey, correlatedJobKey)
		}
		if found.DispatchID != result.DispatchID {
			t.Errorf("%q dispatch ID = %q, want %q", kind, found.DispatchID, result.DispatchID)
		}
		if found.JobID == "" {
			t.Errorf("%q job ID is empty", kind)
		} else if correlatedJobID == "" {
			correlatedJobID = found.JobID
		} else if found.JobID != correlatedJobID {
			t.Errorf("%q job ID = %q, want shared ID %q", kind, found.JobID, correlatedJobID)
		}
	}
}

// TestPublicQueueContractDispatchContext verifies dispatch propagates context without changing the queue lifecycle.
func TestPublicQueueContractDispatchContext(t *testing.T) {
	type contextKey string
	const markerKey contextKey = "public-contract-marker"

	q, err := queue.NewWorkerpool(queue.WithWorkers(1))
	if err != nil {
		t.Fatalf("new workerpool queue: %v", err)
	}
	t.Cleanup(func() {
		if shutdownErr := q.Shutdown(context.Background()); shutdownErr != nil {
			t.Errorf("base shutdown: %v", shutdownErr)
		}
	})

	seen := make(chan string, 1)
	q.Register("contract:lifecycle", func(ctx context.Context, _ queue.Message) error {
		value, _ := ctx.Value(markerKey).(string)
		seen <- value
		return nil
	})
	if err := q.StartWorkers(context.Background()); err != nil {
		t.Fatalf("start workers: %v", err)
	}
	if err := q.StartWorkers(context.Background()); err != nil {
		t.Fatalf("idempotent start: %v", err)
	}
	if err := q.Ready(context.Background()); err != nil {
		t.Fatalf("ready: %v", err)
	}
	ctx := context.WithValue(t.Context(), markerKey, "request-42")
	if _, err := q.Dispatch(ctx, queue.NewJob("contract:lifecycle").OnQueue("default")); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	select {
	case value := <-seen:
		if value != "request-42" {
			t.Fatalf("handler context marker = %q, want %q", value, "request-42")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("workerpool handler did not run")
	}

	if err := q.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if err := q.Shutdown(context.Background()); err != nil {
		t.Fatalf("idempotent shutdown: %v", err)
	}
	if _, err := q.Dispatch(ctx, queue.NewJob("contract:lifecycle").OnQueue("default")); !errors.Is(err, queue.ErrQueuerShuttingDown) {
		t.Fatalf("dispatch after shutdown error = %v, want ErrQueuerShuttingDown", err)
	}
}
