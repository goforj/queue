//go:build ignore
// +build ignore

// examplegen:manual

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"goforj.dev/queue"
)

// main logs queue events for successful, retried, and rejected jobs.
func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	var flakyAttempts atomic.Int32
	ctx := context.Background()

	observer := queue.ObserverFunc(func(ctx context.Context, event queue.Event) {
		logger.Info("queue event",
			"layer", event.Layer,
			"kind", event.Kind,
			"driver", event.Driver,
			"queue", event.Queue,
			"dispatch_id", event.DispatchID,
			"job_id", event.JobID,
			"job_type", event.JobType,
			"attempt", event.Attempt,
			"max_retry", event.MaxRetry,
			"duration", event.Duration,
			"err", event.Err,
		)
	})

	q, err := queue.New(
		queue.Config{Driver: queue.DriverWorkerpool},
		queue.WithObserver(observer),
	)
	if err != nil {
		logger.Error("create queue", "err", err)
		os.Exit(1)
	}

	q.Register("emails:send", func(ctx context.Context, m queue.Message) error {
		var payload struct {
			To string `json:"to"`
		}
		if err := m.Bind(&payload); err != nil {
			return err
		}
		fmt.Println("sending", payload.To)
		return nil
	})
	q.Register("emails:flaky", func(ctx context.Context, m queue.Message) error {
		if flakyAttempts.Add(1) == 1 {
			return errors.New("transient smtp error")
		}
		return nil
	})
	q.Register("emails:fail", func(ctx context.Context, m queue.Message) error {
		return errors.New("terminal failure")
	})

	if err := q.StartWorkers(ctx); err != nil {
		logger.Error("start workers", "err", err)
		os.Exit(1)
	}
	defer q.Shutdown(ctx)

	_, _ = q.Dispatch(ctx,
		queue.NewJob("emails:send").
			Payload(map[string]any{"to": "user@example.com"}).
			OnQueue("default").
			Timeout(2*time.Second),
	)

	dup := queue.NewJob("emails:send").
		Payload(map[string]any{"to": "dupe@example.com"}).
		OnQueue("default").
		UniqueFor(5 * time.Second)
	_, _ = q.Dispatch(ctx, dup)
	_, _ = q.Dispatch(ctx, dup)

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, _ = q.Dispatch(cancelCtx, queue.NewJob("emails:send").OnQueue("default"))

	_, _ = q.Dispatch(ctx, queue.NewJob("emails:flaky").OnQueue("default").Retry(1))
	_, _ = q.Dispatch(ctx, queue.NewJob("emails:fail").OnQueue("default").Retry(0))

	time.Sleep(500 * time.Millisecond)
}
