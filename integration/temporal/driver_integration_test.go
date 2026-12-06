//go:build integration

package temporal

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goforj/queue"
	"github.com/goforj/queue/driver/temporalqueue"
	"github.com/goforj/queue/queueconfig"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// newDriverResource creates the public production driver against the pinned local server.
func newDriverResource(t *testing.T, name string, options ...worker.Options) *queue.Queue {
	t.Helper()
	var workerOptions worker.Options
	if len(options) > 0 {
		workerOptions = options[0]
	}
	q, err := temporalqueue.NewWithConfig(temporalqueue.Config{
		DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: name},
		ClientOptions:    client.Options{HostPort: temporalAddress, Interceptors: []interceptor.ClientInterceptor{&interceptor.ClientInterceptorBase{}}, ConnectionOptions: client.ConnectionOptions{GetSystemInfoTimeout: 20 * time.Second}},
		WorkerOptions:    workerOptions, DefaultActivityTimeout: 5 * time.Second, ShutdownTimeout: 5 * time.Second,
	}, queue.WithWorkers(4))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := q.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return q
}

// waitDriverState waits for a durable condition under the test deadline.
func waitDriverState(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(25 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if condition() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("driver state did not settle")
		case <-tick.C:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
}

// TestTemporalDriverPortableDispatch exercises public registration, bytes, retry and correlation.
func TestTemporalDriverPortableDispatch(t *testing.T) {
	requireTemporalServer(t)
	q := newDriverResource(t, fmt.Sprintf("driver-job-%d", time.Now().UnixNano()))
	var calls atomic.Int32
	messages := make(chan queue.Message, 2)
	q.Register("reports:build", func(_ context.Context, m queue.Message) error {
		calls.Add(1)
		messages <- m
		if m.Attempt == 0 {
			return fmt.Errorf("transient private detail")
		}
		return nil
	})
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := q.Dispatch(t.Context(), queue.NewJob("reports:build").Payload([]byte(" exact bytes \n")).Retry(1).Backoff(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	waitDriverState(t, func() bool { return calls.Load() == 2 })
	for attempt := range 2 {
		m := <-messages
		if m.Attempt != attempt || m.DispatchID != result.DispatchID || m.JobID == "" || string(m.PayloadBytes()) != " exact bytes \n" {
			t.Fatalf("unexpected delivery: %+v bytes=%q", m, m.PayloadBytes())
		}
	}
}

// TestTemporalDriverCanceledDelay preserves native cancellation before a delayed job executes.
func TestTemporalDriverCanceledDelay(t *testing.T) {
	requireTemporalServer(t)
	name := fmt.Sprintf("driver-cancel-%d", time.Now().UnixNano())
	q := newDriverResource(t, name)
	q.Register("business", func(context.Context, queue.Message) error { t.Error("canceled delayed member executed"); return nil })
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := q.Dispatch(t.Context(), queue.NewJob("business").Delay(time.Hour))
	id := result.DispatchID
	if err != nil {
		t.Fatal(err)
	}
	c, _ := temporalqueue.Client(q)
	waitDriverState(t, func() bool {
		description, err := c.DescribeWorkflowExecution(t.Context(), id, "")
		return err == nil && description.WorkflowExecutionInfo.HistoryLength >= 5
	})
	if err := c.CancelWorkflow(t.Context(), id, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.GetWorkflow(t.Context(), id, "").Get(t.Context(), nil); err == nil {
		t.Fatal("canceled delayed job closed successfully")
	}
}

// TestTemporalDriverDeploymentRolloutAndRollback preserves SDK deployment routing for ordinary jobs.
func TestTemporalDriverDeploymentRolloutAndRollback(t *testing.T) {
	requireTemporalServer(t)
	name := fmt.Sprintf("driver-deployment-%d", time.Now().UnixNano())
	options := worker.Options{DeploymentOptions: worker.DeploymentOptions{
		UseVersioning:             true,
		Version:                   worker.WorkerDeploymentVersion{DeploymentName: name, BuildID: "a"},
		DefaultVersioningBehavior: workflow.VersioningBehaviorPinned,
	}}
	first := newDriverResource(t, name, options)
	first.Register("deployment-job", func(context.Context, queue.Message) error { return nil })
	if err := first.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	sdk, err := temporalqueue.Client(first)
	if err != nil {
		t.Fatal(err)
	}
	deployment := sdk.WorkerDeploymentClient().GetHandle(name)
	checkVersion := func(build string) {
		t.Helper()
		waitDriverState(t, func() bool {
			_, err := deployment.SetCurrentVersion(t.Context(), client.WorkerDeploymentSetCurrentVersionOptions{BuildID: build})
			return err == nil
		})
		result, err := first.Dispatch(t.Context(), queue.NewJob("deployment-job"))
		if err != nil {
			t.Fatal(err)
		}
		if err := sdk.GetWorkflow(t.Context(), result.DispatchID, "").Get(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		description, err := sdk.DescribeWorkflowExecution(t.Context(), result.DispatchID, "")
		if err != nil {
			t.Fatal(err)
		}
		info := description.GetWorkflowExecutionInfo().GetVersioningInfo()
		if info.GetBehavior() != enums.VERSIONING_BEHAVIOR_PINNED || info.GetDeploymentVersion().GetBuildId() != build {
			t.Fatalf("job deployment = %+v, want pinned build %s", info, build)
		}
	}
	checkVersion("a")
	options.DeploymentOptions.Version.BuildID = "b"
	second := newDriverResource(t, name, options)
	second.Register("deployment-job", func(context.Context, queue.Message) error { return nil })
	if err := second.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkVersion("b")
	checkVersion("a")
}
