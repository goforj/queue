package queue

import (
	"context"

	"github.com/goforj/queue/internal/job"
)

// cloneJobPayload preserves nil-versus-empty payload semantics while isolating mutable bytes.
func cloneJobPayload(payload []byte) []byte {
	if payload == nil {
		return nil
	}
	cloned := make([]byte, len(payload))
	copy(cloned, payload)
	return cloned
}

// messageFromJob isolates the executor's message at the public handler boundary.
func messageFromJob(message job.Context) Message {
	return Message{SchemaVersion: message.SchemaVersion, DispatchID: message.DispatchID, JobID: message.JobID, Attempt: message.Attempt, JobType: message.JobType, payload: message.PayloadBytes()}
}

// messageToJob preserves middleware message replacement across the executor boundary.
func messageToJob(message Message) job.Context {
	return job.NewContext(message.SchemaVersion, message.DispatchID, message.JobID, message.Attempt, message.JobType, message.payload)
}

// dispatchResultFromJob exposes the accepted dispatch identity.
func dispatchResultFromJob(result job.DispatchResult) DispatchResult {
	return DispatchResult{DispatchID: result.DispatchID}
}

// jobMiddlewareAdapter translates executor messages around public middleware.
type jobMiddlewareAdapter struct{ middleware Middleware }

// Handle preserves middleware message replacement and context changes.
func (a jobMiddlewareAdapter) Handle(ctx context.Context, message job.Context, next job.Next) error {
	return a.middleware.Handle(ctx, messageFromJob(message), func(nextContext context.Context, nextMessage Message) error {
		return next(nextContext, messageToJob(nextMessage))
	})
}

// middlewaresToJob filters absent middleware while preserving declaration order.
func middlewaresToJob(middlewares []Middleware) []job.Middleware {
	if middlewares == nil {
		return nil
	}
	converted := make([]job.Middleware, 0, len(middlewares))
	for _, middleware := range middlewares {
		if middleware != nil {
			converted = append(converted, jobMiddlewareAdapter{middleware: middleware})
		}
	}
	return converted
}
