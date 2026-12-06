//go:build integration

package temporal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goforj/queue"
	"github.com/goforj/queue/driver/temporalqueue"
	"github.com/goforj/queue/queueconfig"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
)

// readRoutingHistory retains the actual service history for route and replay assertions.
func readRoutingHistory(t *testing.T, ctx context.Context, sdk client.Client, id, run string) *history.History {
	t.Helper()
	recorded := &history.History{}
	iterator := sdk.GetWorkflowHistory(ctx, id, run, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for iterator.HasNext() {
		event, err := iterator.Next()
		if err != nil {
			t.Fatal(err)
		}
		recorded.Events = append(recorded.Events, event)
	}
	if len(recorded.Events) == 0 || recorded.Events[0].GetWorkflowExecutionStartedEventAttributes() == nil {
		t.Fatal("accepted input is missing")
	}
	return recorded
}

// hasResourceRoutingMarker identifies the SDK version bridge rather than inferring it from successful execution.
func hasResourceRoutingMarker(recorded *history.History) bool {
	for _, event := range recorded.Events {
		marker := event.GetMarkerRecordedEventAttributes()
		if marker == nil {
			continue
		}
		payload := marker.Details["change-id"]
		if payload == nil {
			continue
		}
		var id string
		if converter.GetDefaultDataConverter().FromPayloads(payload, &id) == nil && id == "goforj.queue.resource-routing" {
			return true
		}
	}
	return false
}

// replaceActivityRoute changes only a target in an otherwise service-accepted definition.
func replaceActivityRoute(t *testing.T, input map[string]json.RawMessage) {
	t.Helper()
	if _, ok := input["ActivityQueue"]; !ok {
		t.Fatal("activity routing field missing")
	}
	input["ActivityQueue"] = json.RawMessage(`"unconfigured-activity-route"`)
}

// TestTemporalDriverDirectResourceRoutes exercises actual SDK starts against production combined and split registrations.
func TestTemporalDriverDirectResourceRoutes(t *testing.T) {
	requireTemporalServer(t)
	for _, split := range []bool{false, true} {
		t.Run(fmt.Sprintf("split=%t", split), func(t *testing.T) {
			name := fmt.Sprintf("direct-routes-%t-%d", split, time.Now().UnixNano())
			cfg := temporalqueue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: name}, ClientOptions: client.Options{HostPort: temporalAddress}, DefaultActivityTimeout: time.Second, ShutdownTimeout: 5 * time.Second}
			workflowQueue := name
			if split {
				cfg.WorkflowTaskQueue = name + "-workflows"
				cfg.ActivityTaskQueue = name + "-activities"
				workflowQueue = cfg.WorkflowTaskQueue
			}
			q, err := temporalqueue.NewWithConfig(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := q.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			var calls atomic.Int32
			q.Register("route-business", func(context.Context, queue.Message) error { calls.Add(1); return nil })
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			if err := q.StartWorkers(ctx); err != nil {
				t.Fatal(err)
			}
			sdk, err := temporalqueue.Client(q)
			if err != nil {
				t.Fatal(err)
			}
			result, err := q.Dispatch(ctx, queue.NewJob("route-business"))
			if err != nil {
				t.Fatal(err)
			}
			id := result.DispatchID
			if err := sdk.GetWorkflow(ctx, id, "").Get(ctx, nil); err != nil {
				t.Fatal(err)
			}
			original := readRoutingHistory(t, ctx, sdk, id, "")
			start := original.Events[0].GetWorkflowExecutionStartedEventAttributes()
			cases := []string{"valid", "invalid-route"}
			for _, target := range cases {
				var input map[string]json.RawMessage
				if err := converter.GetDefaultDataConverter().FromPayloads(start.Input, &input); err != nil {
					t.Fatal(err)
				}
				if target != "valid" {
					replaceActivityRoute(t, input)
				}
				before := calls.Load()
				run, err := sdk.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: id, TaskQueue: workflowQueue, WorkflowIDReusePolicy: enums.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE}, start.WorkflowType.Name, input)
				if err != nil {
					t.Fatal(err)
				}
				completion, stop := context.WithTimeout(ctx, 5*time.Second)
				err = run.Get(completion, nil)
				stop()
				recorded := readRoutingHistory(t, ctx, sdk, id, run.GetRunID())
				if target == "valid" {
					if err != nil || calls.Load() != before+1 || !hasResourceRoutingMarker(recorded) {
						t.Fatal("valid direct start did not exercise production routing", split, err)
					}
				} else {
					var application *temporal.ApplicationError
					if !errors.As(err, &application) || application.Type() != "goforj.invalid.v1" || !application.NonRetryable() {
						t.Fatal("direct route rejection changed", target, err)
					}
					if calls.Load() != before {
						t.Fatal("invalid route reached an application handler")
					}
					for _, event := range recorded.Events {
						if event.GetActivityTaskScheduledEventAttributes() != nil || event.GetWorkflowPropertiesModifiedEventAttributes() != nil {
							t.Fatal("invalid route produced an activity or metadata command", target)
						}
					}
				}
			}
		})
	}
}
