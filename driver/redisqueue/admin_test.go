package redisqueue

import (
	"context"
	"errors"
	"testing"
	"time"

	"goforj.dev/queue"
	"goforj.dev/queue/queueconfig"
)

// TestWeightedQueues checks actual claim order, pause fallback and queue-scoped clear.
func TestWeightedQueues(t *testing.T) {
	cfg, _ := fixture(t)
	cfg.DefaultQueue += "_default"
	cfg.Queues = map[string]int{"fast": 3, "default": 1}
	s, err := open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.pool.Close()
	ctx := t.Context()
	fast := queue.PhysicalQueueName(cfg.DefaultQueue, "fast")
	for _, name := range []string{fast, cfg.DefaultQueue} {
		for range 12 {
			if err := s.Dispatch(ctx, queue.NewJob("job").OnQueue(name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	counts := map[string]int{}
	for range 12 {
		c, err := s.group.take(ctx)
		if err != nil || c == nil {
			t.Fatal(err)
		}
		counts[c.source.name]++
		if err := c.source.move(ctx, c, "ack", 0); err != nil {
			t.Fatal(err)
		}
	}
	if counts[fast] != 9 || counts[cfg.DefaultQueue] != 3 {
		t.Fatal(counts)
	}
	if err := s.Pause(ctx, fast); err != nil {
		t.Fatal(err)
	}
	c, err := s.group.take(ctx)
	if err != nil || c == nil || c.source.name != cfg.DefaultQueue {
		t.Fatal("pause fallback failed", err)
	}
	if err := s.ClearQueue(ctx, cfg.DefaultQueue); err != nil {
		t.Fatal(err)
	}
	if err := s.move(ctx, c, "ack", 0); !errors.Is(err, errLost) {
		t.Fatal(err)
	}
	stats, err := s.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.ByQueue[fast].Pending != 3 || stats.ByQueue[cfg.DefaultQueue].Active != 0 || stats.ThroughputByQueue[fast].Hour.Processed != 9 {
		t.Fatal(stats)
	}
}

// TestActiveCancellation revokes ownership from another pool before replaying the job.
func TestActiveCancellation(t *testing.T) {
	cfg, s := fixture(t)
	started := make(chan struct{})
	stopped := make(chan struct{})
	q := startQueue(t, cfg, func(ctx context.Context, m queue.Message) error {
		close(started)
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	})
	if _, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(cfg.DefaultQueue)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("missing start")
	}
	ctx := t.Context()
	list, err := q.ListJobs(ctx, queue.ListJobsOptions{State: queue.JobStateActive})
	if err != nil || len(list.Jobs) != 1 {
		t.Fatal(list, err)
	}
	id := list.Jobs[0].ID
	if q.DeleteJob(ctx, cfg.DefaultQueue, id) == nil || q.RetryJob(ctx, cfg.DefaultQueue, id) == nil {
		t.Fatal("active job was mutable")
	}
	if err := s.Pause(ctx, s.name); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelJob(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.RetryJob(ctx, s.name, id); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("handler ignored revocation")
	}
	pending, err := q.ListJobs(ctx, queue.ListJobsOptions{})
	if err != nil || pending.Total != 1 || pending.Jobs[0].ID != id {
		t.Fatal(pending, err)
	}
}

// TestRetention checks pagination, retry diagnostics and the oldest-first archive cap.
func TestRetention(t *testing.T) {
	cfg, _ := fixture(t)
	cfg.ArchiveLimit = 2
	s, err := open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.pool.Close()
	ctx := t.Context()
	for i := range 3 {
		if err := s.Dispatch(ctx, queue.NewJob("invoice").OnQueue(s.name).Payload([]byte{byte(i)})); err != nil {
			t.Fatal(err)
		}
		c, err := s.take(ctx)
		if err != nil || c == nil {
			t.Fatal(err)
		}
		if err := s.settle(ctx, c, "fail", 0, "bad card"); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 2 {
		res, err := s.ListJobs(ctx, queue.ListJobsOptions{State: queue.JobStateArchived, Page: i + 1, PageSize: 1})
		if err != nil || res.Total != 2 || len(res.Jobs) != 1 || res.Jobs[0].Payload != string([]byte{byte(i + 1)}) || res.Jobs[0].LastError != "bad card" {
			t.Fatal(res, err)
		}
	}
	if s.count(t, "failed") != 2 || s.count(t, "errors") != 2 || s.count(t, "states") != 2 {
		t.Fatal("retained expired metadata")
	}
	stats, err := s.Stats(ctx)
	if err != nil || stats.ByQueue[s.name].Failed != 3 {
		t.Fatal(stats, err)
	}
}

// TestRejectedAdmin ensures invalid input cannot mutate existing jobs.
func TestRejectedAdmin(t *testing.T) {
	_, s := fixture(t)
	ctx := t.Context()
	for _, cfg := range []Config{{DB: -1}, {ArchiveLimit: -1}, {Queues: map[string]int{"x": 0}}, {DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: "a_default"}, Queues: map[string]int{"x": 1, "a_x": 2}}} {
		cfg.Addr = "localhost"
		if _, err := NewWithConfig(cfg); err == nil {
			t.Fatal("accepted bad config", cfg)
		}
	}
	if s.DeleteJob(ctx, s.name, "missing") == nil || s.CancelJob(ctx, "invalid") == nil {
		t.Fatal("accepted invalid operation")
	}
	if _, err := s.History(ctx, s.name, "never"); err == nil {
		t.Fatal("unknown window")
	}
	for _, opts := range []queue.ListJobsOptions{{State: "invalid"}, {Page: int(^uint(0) >> 1)}, {Queue: "  "}} {
		if _, err := s.ListJobs(ctx, opts); err == nil {
			t.Fatal(opts)
		}
	}
}

// TestRetryPromotion observes a real application failure before manual replay.
func TestRetryPromotion(t *testing.T) {
	cfg, _ := fixture(t)
	q := startWithSchedule(t, cfg, func(context.Context, queue.Message) error { return errors.New("temporary") }, retryDelay)
	ctx := t.Context()
	if _, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(cfg.DefaultQueue).Retry(1)); err != nil {
		t.Fatal(err)
	}
	var job queue.JobSnapshot
	waitFor(t, func() bool {
		res, err := q.ListJobs(ctx, queue.ListJobsOptions{State: queue.JobStateRetry})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Jobs) == 0 {
			return false
		}
		job = res.Jobs[0]
		return true
	})
	if job.Attempt != 1 || job.LastError == "" || job.NextProcessAt == nil || time.Until(*job.NextProcessAt) < 10*time.Second {
		t.Fatal(job)
	}
	if err := q.RetryJob(ctx, cfg.DefaultQueue, job.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		res, err := q.ListJobs(ctx, queue.ListJobsOptions{State: queue.JobStateArchived})
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Jobs) == 1 && res.Jobs[0].ID == job.ID
	})
}

// TestNamedSubscription keeps dedicated workers from silently draining the default queue.
func TestNamedSubscription(t *testing.T) {
	cfg, _ := fixture(t)
	cfg.Queues = map[string]int{cfg.DefaultQueue + "fast": 1}
	s, err := open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.pool.Close()
	ctx := t.Context()
	if err := s.Dispatch(ctx, queue.NewJob("invoice").OnQueue(s.name)); err != nil {
		t.Fatal(err)
	}
	if c, err := s.group.take(ctx); err != nil || c != nil {
		t.Fatal("consumed unsubscribed queue", c, err)
	}
	if err := s.Dispatch(ctx, queue.NewJob("invoice").OnQueue(cfg.DefaultQueue+"fast")); err != nil {
		t.Fatal(err)
	}
	c, err := s.group.take(ctx)
	if err != nil || c == nil || c.source.name != cfg.DefaultQueue+"fast" {
		t.Fatal("missing named job", err)
	}
	if err := c.source.move(ctx, c, "ack", 0); err != nil {
		t.Fatal(err)
	}
	if s.count(t, "jobs") != 1 {
		t.Fatal("default queue affected")
	}
}

// TestHistoryAfterResume verifies a pause blocks reservations and each reporting window includes the settlement.
func TestHistoryAfterResume(t *testing.T) {
	_, s := fixture(t)
	ctx := t.Context()
	if points, err := s.History(ctx, s.name, ""); err != nil || len(points) != 1 || points[0].Processed != 0 {
		t.Fatalf("initial history = %v, %v", points, err)
	}
	if err := s.Pause(ctx, s.name); err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch(ctx, queue.NewJob("test").OnQueue(s.name)); err != nil {
		t.Fatal(err)
	}
	if c, err := s.take(ctx); err != nil || c != nil {
		t.Fatalf("paused claim = %v, %v", c, err)
	}
	if err := s.Resume(ctx, s.name); err != nil {
		t.Fatal(err)
	}
	c, err := s.take(ctx)
	if err != nil || c == nil {
		t.Fatalf("resumed claim = %v, %v", c, err)
	}
	if err := s.finish(c, "fail", 0, "failure"); err != nil {
		t.Fatal(err)
	}
	for _, window := range []queue.QueueHistoryWindow{queue.QueueHistoryHour, queue.QueueHistoryDay, queue.QueueHistoryWeek} {
		points, err := s.History(ctx, s.name, window)
		if err != nil || len(points) != 1 || points[0].Processed != 1 || points[0].Failed != 1 {
			t.Fatalf("%s history = %v, %v", window, points, err)
		}
	}
	if _, err := s.History(ctx, " ", ""); err == nil {
		t.Fatal("accepted blank queue")
	}
	_ = s.pool.Close()
	if _, err := s.History(ctx, s.name, ""); err == nil {
		t.Fatal("closed pool returned history")
	}
}
