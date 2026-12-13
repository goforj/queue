package redisqueue

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"goforj.dev/queue"
)

// TestRedisValidation rejects unsupported jobs before writing either the unique key or the payload.
func TestRedisValidation(t *testing.T) {
	s, err := open(Config{Addr: "unused"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.pool.Close()
	base := queue.NewJob("invoice").OnQueue("default")
	for _, job := range []queue.Job{queue.NewJob(" ").OnQueue("default"), queue.NewJob("invoice"), base.UniqueFor(time.Millisecond), base.Retry(2147483647), base.Backoff(time.Second)} {
		if err := s.Dispatch(t.Context(), job); err == nil {
			t.Fatal("accepted unsupported job")
		}
	}
	if err := s.Dispatch(t.Context(), base.Backoff(time.Second)); !errors.Is(err, queue.ErrBackoffUnsupported) {
		t.Fatal(err)
	}
}

// TestUnexpectedExit ensures a handler leaving its goroutine cannot strand work or block shutdown.
func TestUnexpectedExit(t *testing.T) {
	cfg, s := fixture(t)
	q := startQueue(t, cfg, func(context.Context, queue.Message) error { runtime.Goexit(); return nil })
	if _, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(s.name).Retry(0)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return s.count(t, "failed") == 1 })
}

// TestDecoratorPanic isolates application decoration failures from the worker process.
func TestDecoratorPanic(t *testing.T) {
	cfg, s := fixture(t)
	q, err := NewWithConfig(cfg, queue.WithWorkers(1), queue.WithHandlerContextDecorator(func(context.Context) context.Context { panic("boom") }))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Shutdown(context.Background())
	q.Register("invoice", func(context.Context, queue.Message) error { t.Error("handler invoked"); return nil })
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(s.name).Retry(0)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return s.count(t, "failed") == 1 })
}

// TestRemoteBurst exercises independent producer and worker pools after all workers go idle.
func TestRemoteBurst(t *testing.T) {
	cfg, s := fixture(t)
	producer, err := New(cfg.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Shutdown(context.Background())
	entered := make(chan struct{}, 3)
	release := make(chan struct{})
	startQueue(t, cfg, func(ctx context.Context, m queue.Message) error {
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	defer close(release)
	time.Sleep(300 * time.Millisecond)
	for range 3 {
		if _, err := producer.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(s.name)); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("burst did not wake all workers")
		}
	}
	stats, err := producer.Stats(t.Context())
	if err != nil || stats.ByQueue[s.name].Active != 3 {
		t.Fatal("active state", err, stats.ByQueue[s.name])
	}
}
