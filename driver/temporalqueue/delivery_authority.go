package temporalqueue

import (
	"context"
	"errors"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"reflect"
)

// verifyDeliveryParent rejects copied reset tasks and verifies the original immutable job input.
func (b *backend) verifyDeliveryParent(ctx context.Context, d delivery) error {
	info := activity.GetInfo(ctx)
	pages := &historyPages{ctx: ctx, service: b.clientBinding.client.WorkflowService(), namespace: b.clientBinding.Namespace(), id: info.WorkflowExecution.ID, runID: info.WorkflowExecution.RunID}
	event, err := pages.Next()
	if err != nil {
		return err
	}
	start := event.GetWorkflowExecutionStartedEventAttributes()
	if event.EventId != 1 || start == nil || start.OriginalExecutionRunId != info.WorkflowExecution.RunID || start.FirstExecutionRunId != info.WorkflowExecution.RunID || start.Attempt != 1 || start.RetryPolicy != nil || start.CronSchedule != "" || start.ParentWorkflowExecution != nil || start.ContinuedExecutionRunId != "" || start.TaskQueue.GetName() != b.workflowQueue {
		return errAssociationRejected
	}
	dc := converter.WithDataConverterSerializationContext(b.clientBinding.options.DataConverter, converter.WorkflowSerializationContext{Namespace: b.clientBinding.Namespace(), WorkflowID: info.WorkflowExecution.ID})
	if start.WorkflowType.GetName() == jobWorkflowType {
		var expected delivery
		if err := dc.FromPayloads(start.Input, &expected); err != nil {
			return err
		}
		if expected.Metadata.DispatchID != info.WorkflowExecution.ID || info.ActivityID != expected.Metadata.JobID || !reflect.DeepEqual(expected, d) {
			return errAssociationRejected
		}
		return nil
	}
	return errAssociationRejected
}

// errAssociationRejected distinguishes definite job identity mismatches from unavailable authority.
var errAssociationRejected = errors.New("job association rejected")
