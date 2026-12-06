package job

import (
	"context"
	"time"
)

// EventKind identifies one job lifecycle fact.
type EventKind string

const (
	// EventDispatchStarted marks the beginning of logical dispatch submission.
	EventDispatchStarted EventKind = "dispatch_started"
	// EventDispatchSucceeded records that a logical dispatch was accepted.
	EventDispatchSucceeded EventKind = "dispatch_succeeded"
	// EventDispatchFailed records that a logical dispatch was rejected.
	EventDispatchFailed EventKind = "dispatch_failed"
	// EventJobStarted records the beginning of a logical handler attempt.
	EventJobStarted EventKind = "job_started"
	// EventJobSucceeded records a committed logical job success.
	EventJobSucceeded EventKind = "job_succeeded"
	// EventJobFailed records a permanent or exhausted logical job failure.
	EventJobFailed EventKind = "job_failed"
)

// Event carries internal job facts and correlation into public observer adapters.
type Event struct {
	SchemaVersion int
	EventID       string
	Kind          EventKind
	DispatchID    string
	JobID         string
	Attempt       int
	JobType       string
	JobKey        string
	Queue         string
	Duration      time.Duration
	Time          time.Time
	Err           error
}

// Observer receives internal job events.
type Observer interface {
	// Observe consumes one best-effort job fact.
	Observe(ctx context.Context, event Event)
}

// ObserverFunc adapts a function to Observer.
type ObserverFunc func(ctx context.Context, event Event)

// Observe calls the wrapped observer function.
func (f ObserverFunc) Observe(ctx context.Context, event Event) {
	f(ctx, event)
}

// safeObserve prevents observer panics or nil contexts from changing job execution.
func safeObserve(ctx context.Context, observer Observer, event Event) {
	if observer == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	defer func() {
		_ = recover()
	}()
	observer.Observe(ctx, event)
}
