// Package contextpropagation carries bounded correlation across Queue deliveries.
package contextpropagation

import (
	"context"
	"encoding/json"
)

const (
	maxEntries = 32
	maxBytes   = 8192
)

// Propagator snapshots metadata from a producer and extracts it on a worker.
// Implementations must be safe for concurrent use.
type Propagator interface {
	Inject(context.Context) map[string]string
	Extract(context.Context, map[string]string) context.Context
}

// Capture snapshots valid metadata without retaining the caller's map.
func Capture(ctx context.Context, propagator Propagator) json.RawMessage {
	if propagator == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fields := propagator.Inject(ctx)
	if len(fields) == 0 || len(fields) > maxEntries {
		return nil
	}
	size := 0
	for key, value := range fields {
		size += len(key) + len(value)
		if size > maxBytes {
			return nil
		}
	}
	encoded, _ := json.Marshal(fields)
	if len(encoded) > maxBytes {
		return nil
	}
	return encoded
}

// Restore extracts valid metadata and retains the worker's cancellation and deadline.
func Restore(ctx context.Context, propagator Propagator, carrier json.RawMessage) context.Context {
	if propagator == nil || len(carrier) == 0 || len(carrier) > maxBytes {
		return ctx
	}
	var fields map[string]string
	if json.Unmarshal(carrier, &fields) != nil || len(fields) == 0 || len(fields) > maxEntries {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if extracted := propagator.Extract(ctx, fields); extracted != nil {
		return executionContext{Context: ctx, extracted: extracted}
	}
	return ctx
}

// executionContext takes lifetime from the worker and values from extraction.
type executionContext struct {
	context.Context
	extracted context.Context
}

// Value falls back to the worker's values when extraction does not supply a key.
func (c executionContext) Value(key any) any {
	if value := c.extracted.Value(key); value != nil {
		return value
	}
	return c.Context.Value(key)
}
