package temporalqueue

import (
	"context"
	"errors"
	"reflect"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
)

// ErrAcceptanceUnknown means the returned identity needs reconciliation before any new submission.
// Calling Dispatch again creates a new identity and can duplicate application effects.
var ErrAcceptanceUnknown = errors.New("Temporal workflow acceptance is unresolved")

// acceptJob keeps one immutable identity across retries and verifies the original input on collision.
func (b *backend) acceptJob(ctx context.Context, input delivery) error {
	id := input.Metadata.DispatchID
	options := client.StartWorkflowOptions{ID: id, TaskQueue: b.workflowQueue, WorkflowIDReusePolicy: enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE, WorkflowIDConflictPolicy: enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL, WorkflowExecutionErrorWhenAlreadyStarted: true}
	for attempt := 0; attempt < 2; attempt++ {
		_, err := b.clientBinding.client.ExecuteWorkflow(ctx, options, jobWorkflowType, input)
		if err == nil {
			return nil
		}
		var duplicate *serviceerror.WorkflowExecutionAlreadyStarted
		if errors.As(err, &duplicate) {
			return b.reconcileJob(ctx, duplicate.RunId, input)
		}

		var invalid *serviceerror.InvalidArgument
		var forbidden *serviceerror.PermissionDenied
		var missing *serviceerror.NamespaceNotFound
		if errors.As(err, &invalid) || errors.As(err, &forbidden) || errors.As(err, &missing) {
			if attempt > 0 {
				return ErrAcceptanceUnknown
			}
			return errors.New("Temporal workflow start rejected")
		}

		if ctx.Err() != nil {
			return ErrAcceptanceUnknown
		}
		if attempt == 0 {
			timer := time.NewTimer(50 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ErrAcceptanceUnknown
			case <-timer.C:
			}
		}
	}
	return ErrAcceptanceUnknown
}

// reconcileJob treats a matching original start as evidence of prior acceptance.
func (b *backend) reconcileJob(ctx context.Context, run string, input delivery) error {
	id := input.Metadata.DispatchID
	if run == "" {
		return ErrAcceptanceUnknown
	}
	pages := &historyPages{ctx: ctx, service: b.clientBinding.client.WorkflowService(), namespace: b.clientBinding.Namespace(), id: id, runID: run}
	event, err := pages.Next()
	if err != nil {
		return ErrAcceptanceUnknown
	}
	start := event.GetWorkflowExecutionStartedEventAttributes()
	if event == nil || event.EventId != 1 || start == nil || start.WorkflowType.GetName() != jobWorkflowType || start.TaskQueue.GetName() != b.workflowQueue || start.OriginalExecutionRunId != run || start.FirstExecutionRunId != run || start.Attempt != 1 || start.RetryPolicy != nil || start.CronSchedule != "" || start.ContinuedExecutionRunId != "" || start.ParentWorkflowExecution != nil {
		return errors.New("Temporal workflow identity collision")
	}
	dc := converter.WithDataConverterSerializationContext(b.clientBinding.options.DataConverter, converter.WorkflowSerializationContext{Namespace: b.clientBinding.Namespace(), WorkflowID: id})
	var actual delivery
	if err := dc.FromPayloads(start.Input, &actual); err != nil {
		return ErrAcceptanceUnknown
	}
	if !reflect.DeepEqual(actual, input) {
		return errors.New("Temporal workflow immutable input collision")
	}
	return nil
}
