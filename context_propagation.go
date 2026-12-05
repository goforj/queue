package queue

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/goforj/queue/busruntime"
	"github.com/goforj/queue/internal/contextpropagation"
	"github.com/goforj/queue/internal/workflow"
)

// ContextPropagator transfers selected context metadata across job deliveries.
// @group Queue
type ContextPropagator = contextpropagation.Propagator

// WithContextPropagator carries bounded metadata separately from application payloads.
// @group Queue
func WithContextPropagator(propagator ContextPropagator) Option {
	return func(options *runtimeOptions) {
		options.contextPropagator = propagator
	}
}

// prepareDeliveryContext restores the producer metadata before worker observations.
func (q *queueCommon) prepareDeliveryContext(ctx context.Context, job Job) context.Context {
	carrier := json.RawMessage(job.jobOptions().metadata.Context)
	if len(carrier) == 0 && workflow.IsDeliveryType(job.Type) && bytes.Contains(job.payload, []byte(`"context"`)) {
		var envelope struct {
			Context json.RawMessage `json:"context"`
		}
		if json.Unmarshal(job.payload, &envelope) == nil {
			carrier = envelope.Context
		}
	}
	if len(carrier) == 0 {
		return ctx
	}
	return busruntime.PreserveDeliveryContext(ctx, contextpropagation.Restore(ctx, q.contextPropagator, carrier))
}
