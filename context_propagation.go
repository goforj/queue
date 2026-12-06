package queue

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/goforj/queue/busruntime"
	"github.com/goforj/queue/internal/contextpropagation"
	"github.com/goforj/queue/internal/job"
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
func (q *queueCommon) prepareDeliveryContext(ctx context.Context, delivery Job) context.Context {
	carrier := json.RawMessage(delivery.jobOptions().metadata.Context)
	if len(carrier) == 0 && delivery.Type == job.DirectDeliveryType && bytes.Contains(delivery.payload, []byte(`"context"`)) {
		var envelope struct {
			Context json.RawMessage `json:"context"`
		}
		if json.Unmarshal(delivery.payload, &envelope) == nil {
			carrier = envelope.Context
		}
	}
	if len(carrier) == 0 {
		return ctx
	}
	return busruntime.PreserveDeliveryContext(ctx, contextpropagation.Restore(ctx, q.contextPropagator, carrier))
}
