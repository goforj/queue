package temporalqueue

import (
	"os"
	"testing"
	"time"

	"go.temporal.io/api/history/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"
)

// TestRecordedV041DelayedJobReplays preserves a real v0.4.1 producer's input,
// routing marker, and delay timer across worker replacement. The pinned dev
// server captured this fake job after v0.4.1 persisted its timer and candidate
// 426e68c completed it. Diagnostic identities and routing names are normalized;
// payload shape, command ordering, durations, and retry policy are retained.
func TestRecordedV041DelayedJobReplays(t *testing.T) {
	raw, err := os.ReadFile("testdata/job-v0.4.1-delayed.json")
	if err != nil {
		t.Fatal(err)
	}
	recorded := &history.History{}
	if err := protojson.Unmarshal(raw, recorded); err != nil {
		t.Fatal(err)
	}
	start := recorded.Events[0].GetWorkflowExecutionStartedEventAttributes()
	var input delivery
	if err := converter.GetDefaultDataConverter().FromPayloads(start.Input, &input); err != nil {
		t.Fatal(err)
	}
	if input.Metadata.DispatchID != "fixture-dispatch" || input.Metadata.JobID != "fixture-job" || string(input.Payload) != " cross version bytes \n" || input.Resolved.Delay != 8*time.Second || input.Resolved.Timeout != 2*time.Second || input.Resolved.MaximumAttempts != 2 {
		t.Fatal("recorded ordinary job contract changed", input)
	}
	policy := portableWorkflows{namespace: "default", queue: input.Metadata.Queue, workflowQueue: input.WorkflowQueue, activityQueue: input.ActivityQueue}
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(policy.jobWorkflow, workflow.RegisterOptions{Name: jobWorkflowType})
	service := &acceptanceHistory{response: &workflowservice.GetWorkflowExecutionHistoryResponse{History: recorded}}
	// ReplayWorkflowExecution preserves the original namespace required by the recorded routing marker.
	if err := replayer.ReplayWorkflowExecution(t.Context(), service, nil, "default", workflow.Execution{ID: input.Metadata.DispatchID, RunID: start.OriginalExecutionRunId}); err != nil {
		t.Fatal(err)
	}
}
