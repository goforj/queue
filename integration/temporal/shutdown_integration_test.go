//go:build integration

package temporal

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"

	"github.com/goforj/queue"
	"github.com/goforj/queue/driver/temporalqueue"
	"github.com/goforj/queue/queueconfig"
	"go.temporal.io/sdk/client"
)

// stopAwareClientInterceptor holds an inherited activity callback after the resource admits it.
type stopAwareClientInterceptor struct {
	interceptor.InterceptorBase
	entered chan struct{}
	once    sync.Once
}

// stopAwareInbound waits for graceful stop before forwarding to the remaining SDK activity pipeline.
type stopAwareInbound struct {
	interceptor.ActivityInboundInterceptorBase
	owner *stopAwareClientInterceptor
}

// InterceptActivity places the barrier between client-level admission and worker-level interceptors.
func (i *stopAwareClientInterceptor) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	return &stopAwareInbound{ActivityInboundInterceptorBase: interceptor.ActivityInboundInterceptorBase{Next: next}, owner: i}
}

// ExecuteActivity retains admitted ownership across the shutdown entry fence.
func (i *stopAwareInbound) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (any, error) {
	i.owner.once.Do(func() { close(i.owner.entered) })
	<-activity.GetWorkerStopChannel(ctx)
	return i.Next.ExecuteActivity(ctx, in)
}

// TestTemporalDriverShutdownDrainsInheritedActivityInterceptor prevents nested admission from rejecting an already accepted callback.
func TestTemporalDriverShutdownDrainsInheritedActivityInterceptor(t *testing.T) {
	requireTemporalServer(t)
	name := fmt.Sprintf("driver-inherited-drain-%d", time.Now().UnixNano())
	barrier := &stopAwareClientInterceptor{entered: make(chan struct{})}
	q, err := temporalqueue.NewWithConfig(temporalqueue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: name}, ClientOptions: client.Options{HostPort: temporalAddress, Interceptors: []interceptor.ClientInterceptor{barrier}}, DefaultActivityTimeout: time.Second, ShutdownTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Shutdown(context.Background())
	q.Register("graceful-result", func(context.Context, queue.Message) error { return nil })
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := q.Dispatch(t.Context(), queue.NewJob("graceful-result"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-barrier.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("inherited interceptor never entered")
	}
	if err := q.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	replacement := newDriverResource(t, name)
	replacement.Register("graceful-result", func(context.Context, queue.Message) error { t.Error("admitted callback was retried"); return nil })
	if err := replacement.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	reader, _ := temporalqueue.Client(replacement)
	if err := reader.GetWorkflow(t.Context(), result.DispatchID, "").Get(t.Context(), nil); err != nil {
		t.Fatalf("admitted inherited callback lost completion: %v", err)
	}
}
