package temporalqueue

import (
	"context"
	"fmt"
	"testing"

	"github.com/goforj/queue/busruntime"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
	"time"
)

// TestPortableJobResourceRouting checks combined and split routes before the first activity is admitted.
func TestPortableJobResourceRouting(t *testing.T) {
	for _, split := range []bool{false, true} {
		for _, mode := range []string{"valid", "logical queue", "workflow queue", "activity queue", "namespace", "legacy"} {
			t.Run(fmt.Sprintf("split=%t/%s", split, mode), func(t *testing.T) {
				policy := portableWorkflows{namespace: "default-test-namespace", queue: "reports", workflowQueue: "reports", activityQueue: "reports"}
				if split {
					policy.workflowQueue = "reports-workflows"
					policy.activityQueue = "reports-activities"
				}
				input := delivery{Version: 1, Type: "business", Metadata: busruntime.DeliveryMetadata{SchemaVersion: 1, DispatchID: "dispatch", JobID: "member", Queue: "reports"}}
				if err := input.resolve(time.Second); err != nil {
					t.Fatal(err)
				}
				input.WorkflowQueue = policy.workflowQueue
				input.ActivityQueue = policy.activityQueue
				switch mode {
				case "logical queue":
					input.Metadata.Queue = "other"
				case "workflow queue":
					input.WorkflowQueue = "other"
				case "activity queue", "legacy":
					input.ActivityQueue = "other"
				case "namespace":
					policy.namespace = "other"
				}
				env := guardedWorkflowEnvironment(t)
				env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: input.Metadata.DispatchID, TaskQueue: policy.workflowQueue})
				env.RegisterWorkflowWithOptions(func(ctx workflow.Context, d delivery) error {
					info := workflow.GetInfo(ctx)
					info.OriginalRunID = info.WorkflowExecution.RunID
					info.FirstRunID = info.OriginalRunID
					return policy.jobWorkflow(ctx, d)
				}, workflow.RegisterOptions{Name: jobWorkflowType})
				calls := 0
				env.RegisterActivityWithOptions(func(ctx context.Context, _ delivery) error {
					calls++
					if activity.GetInfo(ctx).TaskQueue != input.ActivityQueue {
						t.Fatal("scheduled activity route changed")
					}
					return nil
				}, activity.RegisterOptions{Name: deliveryActivityType})
				if mode == "legacy" {
					env.OnGetVersion(portableRoutingChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
				}
				env.ExecuteWorkflow(jobWorkflowType, input)
				if mode == "valid" || mode == "legacy" {
					if err := env.GetWorkflowError(); err != nil || calls != 1 {
						t.Fatal("supported route rejected", calls, err)
					}
				} else {
					requirePropagationCategory(t, env.GetWorkflowError(), false)
					if calls != 0 {
						t.Fatal("route rejection followed activity execution")
					}
				}
			})
		}
	}
}
