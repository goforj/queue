//go:build rediscompare

package rediscompare

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"goforj.dev/queue"
)

// TestAdminContract runs unchanged against the two drivers through the public Queue API.
func TestAdminContract(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR to a disposable Redis server")
	}
	name := fmt.Sprintf("admin%d", time.Now().UnixNano())
	q, err := connect(addr, name)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { must(q.Shutdown(context.Background())) })
	if !queue.SupportsQueueAdmin(q) || !queue.SupportsPause(q) || !queue.SupportsNativeStats(q) {
		t.Fatal("missing admin capabilities")
	}
	jobs := func(state queue.JobState, n int) []queue.JobSnapshot {
		t.Helper()
		res, err := q.ListJobs(ctx, queue.ListJobsOptions{Queue: name, State: state})
		must(err)
		if len(res.Jobs) != n {
			t.Fatalf("%s got %+v want %d", state, res, n)
		}
		return res.Jobs
	}
	send := func(j queue.Job) { t.Helper(); _, err := q.Dispatch(t.Context(), j.OnQueue(name)); must(err) }
	base := queue.NewJob("invoice").Payload([]byte("42")).Retry(2)
	send(base.Delay(time.Hour))
	must(q.Pause(ctx, name))
	delayed := jobs(queue.JobStateScheduled, 1)[0]
	if delayed.ID == "" || delayed.Type != "invoice" || delayed.Payload != "42" || delayed.NextProcessAt == nil || delayed.MaxRetry != 2 {
		t.Fatal(delayed)
	}
	must(q.RetryJob(ctx, name, delayed.ID))
	jobs(queue.JobStateScheduled, 0)
	pending := jobs(queue.JobStatePending, 1)[0]
	must(q.CancelJob(ctx, pending.ID))
	archived := jobs(queue.JobStateArchived, 1)[0]
	must(q.RetryJob(ctx, name, archived.ID))
	must(q.DeleteJob(ctx, name, jobs(queue.JobStatePending, 1)[0].ID))
	jobs(queue.JobStatePending, 0)
	send(base)
	send(base.Delay(time.Hour))
	stats, err := q.Stats(ctx)
	must(err)
	if c := stats.ByQueue[name]; c.Paused != 1 || c.Pending != 1 || c.Scheduled != 1 {
		t.Fatal(c)
	}
	must(q.ClearQueue(ctx, name))
	jobs(queue.JobStatePending, 0)
	jobs(queue.JobStateScheduled, 0)
	received := make(chan queue.Message, 2)
	q.Register("invoice", func(ctx context.Context, m queue.Message) error { received <- m; return nil })
	send(base.UniqueFor(time.Minute))
	if _, err := q.Dispatch(t.Context(), base.OnQueue(name).UniqueFor(time.Minute)); !errors.Is(err, queue.ErrDuplicate) {
		t.Fatalf("expected duplicate, got %v", err)
	}
	must(q.StartWorkers(ctx))
	select {
	case <-received:
		t.Fatal("paused queue delivered")
	case <-time.After(150 * time.Millisecond):
	}
	must(q.Resume(ctx, name))
	select {
	case m := <-received:
		if string(m.PayloadBytes()) != "42" || m.DispatchID == "" {
			t.Fatal(m)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("resume failed")
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		stats, err = q.Stats(ctx)
		must(err)
		c := stats.ByQueue[name]
		if c.Processed > 0 && c.Active == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(c)
		}
		time.Sleep(30 * time.Millisecond)
	}
	for _, window := range []queue.QueueHistoryWindow{queue.QueueHistoryHour, queue.QueueHistoryDay, queue.QueueHistoryWeek} {
		points, err := q.History(ctx, name, window)
		must(err)
		if len(points) == 0 {
			t.Fatalf("empty history for %s", window)
		}
	}
}
