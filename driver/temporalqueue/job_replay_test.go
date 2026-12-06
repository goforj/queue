package temporalqueue

import (
	"testing"
	"time"

	"github.com/goforj/queue/busruntime"
	"go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/history/v1"
	"go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestOrdinaryJobLegacyHistoryReplays preserves the commands accepted before resource routing was versioned.
func TestOrdinaryJobLegacyHistoryReplays(t *testing.T) {
	d := delivery{Version: 1, Type: "business", Payload: []byte("exact application bytes"), WorkflowQueue: "reports", ActivityQueue: "reports", Metadata: busruntime.DeliveryMetadata{SchemaVersion: 1, DispatchID: "dispatch", JobID: "job", Queue: "reports"}}
	if err := d.resolve(time.Second); err != nil {
		t.Fatal(err)
	}
	input, err := converter.GetDefaultDataConverter().ToPayloads(d)
	if err != nil {
		t.Fatal(err)
	}
	route := &taskqueue.TaskQueue{Name: "reports"}
	recorded := &history.History{Events: []*history.HistoryEvent{
		{EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED, Attributes: &history.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &history.WorkflowExecutionStartedEventAttributes{WorkflowType: &common.WorkflowType{Name: jobWorkflowType}, TaskQueue: route, Input: input, Attempt: 1, OriginalExecutionRunId: "run", FirstExecutionRunId: "run", WorkflowTaskTimeout: durationpb.New(10 * time.Second)}}},
		{EventType: enums.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED, Attributes: &history.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &history.WorkflowTaskScheduledEventAttributes{TaskQueue: route, Attempt: 1}}},
		{EventType: enums.EVENT_TYPE_WORKFLOW_TASK_STARTED, Attributes: &history.HistoryEvent_WorkflowTaskStartedEventAttributes{WorkflowTaskStartedEventAttributes: &history.WorkflowTaskStartedEventAttributes{ScheduledEventId: 2}}},
		{EventType: enums.EVENT_TYPE_WORKFLOW_TASK_COMPLETED, Attributes: &history.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &history.WorkflowTaskCompletedEventAttributes{ScheduledEventId: 2, StartedEventId: 3}}},
		{EventType: enums.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED, Attributes: &history.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &history.ActivityTaskScheduledEventAttributes{ActivityId: "job", ActivityType: &common.ActivityType{Name: deliveryActivityType}, TaskQueue: route, Input: input, StartToCloseTimeout: durationpb.New(time.Second), WorkflowTaskCompletedEventId: 4, RetryPolicy: &common.RetryPolicy{InitialInterval: durationpb.New(time.Second), MaximumInterval: durationpb.New(time.Second), BackoffCoefficient: 1, MaximumAttempts: 1}}}},
		{EventType: enums.EVENT_TYPE_ACTIVITY_TASK_STARTED, Attributes: &history.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &history.ActivityTaskStartedEventAttributes{ScheduledEventId: 5, Attempt: 1}}},
		{EventType: enums.EVENT_TYPE_ACTIVITY_TASK_COMPLETED, Attributes: &history.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &history.ActivityTaskCompletedEventAttributes{ScheduledEventId: 5, StartedEventId: 6}}},
		{EventType: enums.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED, Attributes: &history.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &history.WorkflowTaskScheduledEventAttributes{TaskQueue: route, Attempt: 1}}},
		{EventType: enums.EVENT_TYPE_WORKFLOW_TASK_STARTED, Attributes: &history.HistoryEvent_WorkflowTaskStartedEventAttributes{WorkflowTaskStartedEventAttributes: &history.WorkflowTaskStartedEventAttributes{ScheduledEventId: 8}}},
		{EventType: enums.EVENT_TYPE_WORKFLOW_TASK_COMPLETED, Attributes: &history.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &history.WorkflowTaskCompletedEventAttributes{ScheduledEventId: 8, StartedEventId: 9}}},
		{EventType: enums.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED, Attributes: &history.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &history.WorkflowExecutionCompletedEventAttributes{WorkflowTaskCompletedEventId: 10}}},
	}}
	for i, event := range recorded.Events {
		event.EventId = int64(i + 1)
		event.EventTime = timestamppb.New(time.Unix(1700000000+int64(i), 0))
	}
	replayer := worker.NewWorkflowReplayer()
	policy := portableWorkflows{namespace: "default", queue: "reports", workflowQueue: "reports", activityQueue: "reports"}
	replayer.RegisterWorkflowWithOptions(policy.jobWorkflow, workflow.RegisterOptions{Name: jobWorkflowType})
	if err := replayer.ReplayWorkflowHistoryWithOptions(nil, recorded, worker.ReplayWorkflowHistoryOptions{OriginalExecution: workflow.Execution{ID: "dispatch", RunID: "run"}}); err != nil {
		t.Fatal(err)
	}
}
