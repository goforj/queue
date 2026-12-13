package redisqueue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"goforj.dev/queue"
	"goforj.dev/queue/busruntime"
	"goforj.dev/queue/queueconfig"
)

// fixture isolates each case on the explicitly supplied disposable Redis server.
func fixture(t *testing.T) (Config, *store) {
	t.Helper()
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR to a disposable Redis server")
	}
	cfg := Config{Addr: addr, DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: fmt.Sprintf("proof%d", time.Now().UnixNano())}, Lease: 450 * time.Millisecond}
	s, err := open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.pool.Close() })
	return cfg, s
}

// TestConfig rejects missing endpoints and leases too short to renew.
func TestConfig(t *testing.T) {
	for _, cfg := range []Config{{}, {Addr: "localhost", Lease: time.Millisecond}} {
		if _, err := NewWithConfig(cfg); err == nil {
			t.Fatal("accepted invalid config")
		}
	}
	if millis(1) != 1 || millis(0) != 0 || millis(time.Second) != 1000 {
		t.Fatal("milliseconds rounding")
	}
}

// startQueue exercises the same public lifecycle as an application worker.
func startQueue(t *testing.T, cfg Config, h func(context.Context, queue.Message) error) *queue.Queue {
	t.Helper()
	return startWithSchedule(t, cfg, h, func(int) time.Duration { return 100 * time.Millisecond })
}

// startWithSchedule exercises the production retry policy when testing manual promotion.
func startWithSchedule(t *testing.T, cfg Config, h func(context.Context, queue.Message) error, backoff func(int) time.Duration) *queue.Queue {
	t.Helper()
	q, err := newQueue(cfg, backoff, queue.WithWorkers(3))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := q.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	q.Register("invoice", h)
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	return q
}

// waitFor bounds every asynchronous assertion so a missing delivery fails quickly.
func waitFor(t *testing.T, check func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for Redis state")
}

// count reads Redis independently of the worker under test.
func (s *store) count(t *testing.T, key string) int {
	t.Helper()
	c := s.pool.Get()
	defer c.Close()
	n, err := redis.Int(c.Do("HLEN", s.prefix+key))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestPublicQueue verifies delayed delivery, exact bytes and correlation across retry and renewal.
func TestPublicQueue(t *testing.T) {
	cfg, s := fixture(t)
	var calls atomic.Int32
	started := time.Now()
	payload := []byte{0, 255, 33}
	var id string
	var mu sync.Mutex
	q := startQueue(t, cfg, func(ctx context.Context, m queue.Message) error {
		n := calls.Add(1)
		mu.Lock()
		if n == 1 {
			id = m.DispatchID
		}
		if m.DispatchID == "" || m.DispatchID != id || string(m.PayloadBytes()) != string(payload) || time.Since(started) < 90*time.Millisecond {
			t.Errorf("unexpected delivery %+v", m)
		}
		mu.Unlock()
		if n == 1 {
			return errors.New("retry me")
		}
		time.Sleep(2 * cfg.Lease)
		return ctx.Err()
	})
	_, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(cfg.DefaultQueue).Payload(payload).Delay(100*time.Millisecond).Retry(1))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return s.count(t, "jobs") == 0 })
	if calls.Load() != 2 || s.count(t, "failed") != 0 || s.count(t, "owners") != 0 {
		t.Fatalf("calls=%d failed=%d", calls.Load(), s.count(t, "failed"))
	}
}

// TestTerminal distinguishes retryable panics from permanent errors.
func TestTerminal(t *testing.T) {
	cfg, s := fixture(t)
	var calls atomic.Int32
	q := startQueue(t, cfg, func(ctx context.Context, m queue.Message) error {
		calls.Add(1)
		if string(m.PayloadBytes()) == "panic" {
			panic("recovered")
		}
		return busruntime.Permanent(errors.New("invalid"))
	})
	for _, v := range []string{"panic", "permanent"} {
		if _, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(cfg.DefaultQueue).Payload([]byte(v)).Retry(1)); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return s.count(t, "failed") == 2 })
	if calls.Load() != 3 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

// TestConcurrentUnique proves one enqueue wins even across independent connections.
func TestConcurrentUnique(t *testing.T) {
	_, s := fixture(t)
	j := queue.NewJob("invoice").OnQueue(s.name).Payload([]byte("same")).UniqueFor(time.Second)
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.Dispatch(t.Context(), j)
			if err == nil {
				winners.Add(1)
			} else if !errors.Is(err, queue.ErrDuplicate) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 || s.count(t, "jobs") != 1 {
		t.Fatalf("winners=%d", winners.Load())
	}
}

// TestFence ensures a paused worker cannot renew or settle a reclaimed job.
func TestFence(t *testing.T) {
	_, s := fixture(t)
	ctx := t.Context()
	if err := s.Dispatch(ctx, queue.NewJob("invoice").OnQueue(s.name)); err != nil {
		t.Fatal(err)
	}
	a, err := s.take(ctx)
	if err != nil || a == nil {
		t.Fatal("first claim", err)
	}
	time.Sleep(s.lease + 30*time.Millisecond)
	b, err := s.take(ctx)
	if err != nil || b == nil || a.id != b.id || a.token == b.token {
		t.Fatal("reclaim", err)
	}
	for _, op := range []string{"ack", "renew", "retry", "fail"} {
		if err := s.move(ctx, a, op, s.lease); !errors.Is(err, errLost) {
			t.Fatal("stale ownership", op, err)
		}
	}
	if err := s.move(ctx, b, "ack", 0); err != nil {
		t.Fatal(err)
	}
}

// TestCrashRecovery terminates an actual process in the delivery window before acknowledgement.
func TestCrashRecovery(t *testing.T) {
	if name := os.Getenv("REDIGO_TEST_CHILD"); name != "" {
		s, err := open(Config{Addr: os.Getenv("REDIS_TEST_ADDR"), DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: name}, Lease: 450 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		if c, err := s.take(t.Context()); err != nil || c == nil {
			t.Fatal("child claim", err)
		}
		os.Exit(42)
	}
	cfg, s := fixture(t)
	if err := s.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(s.name)); err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCrashRecovery$")
	child.Env = append(os.Environ(), "REDIGO_TEST_CHILD="+s.name)
	if out, err := child.CombinedOutput(); err == nil || child.ProcessState.ExitCode() != 42 {
		t.Fatalf("child %v %s", err, out)
	}
	if s.count(t, "owners") != 1 {
		t.Fatal("missing abandoned lease")
	}
	var calls atomic.Int32
	startQueue(t, cfg, func(context.Context, queue.Message) error { calls.Add(1); return nil })
	waitFor(t, func() bool { return s.count(t, "jobs") == 0 })
	if calls.Load() != 1 {
		t.Fatal("expected one recovered delivery")
	}
}

// TestLostConnection cuts this test's own TCP connection before acknowledgement.
func TestLostConnection(t *testing.T) {
	cfg, s := fixture(t)
	ctx := t.Context()
	if err := s.Dispatch(ctx, queue.NewJob("invoice").OnQueue(s.name)); err != nil {
		t.Fatal(err)
	}
	c, err := s.take(ctx)
	if err != nil || c == nil {
		t.Fatal("claim", err)
	}
	conn := s.pool.Get()
	id, err := redis.Int64(conn.Do("CLIENT", "ID"))
	if err != nil {
		t.Fatal(err)
	}
	admin, err := redis.Dial("tcp", cfg.Addr)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if n, err := redis.Int(admin.Do("CLIENT", "KILL", "ID", id)); err != nil || n != 1 {
		t.Fatal("disconnect", n, err)
	}
	conn.Close()
	if err := s.move(ctx, c, "ack", 0); err == nil {
		t.Fatal("unexpected ack on dead connection")
	}
	time.Sleep(cfg.Lease + 50*time.Millisecond)
	next, err := s.take(ctx)
	if err != nil || next == nil || next.id != c.id {
		t.Fatal("missing redelivery", err)
	}
	if err := s.move(ctx, next, "ack", 0); err != nil {
		t.Fatal(err)
	}
}

// TestTimeout verifies that a cooperative handler exhausts its retry budget.
func TestTimeout(t *testing.T) {
	cfg, s := fixture(t)
	var calls atomic.Int32
	q := startQueue(t, cfg, func(ctx context.Context, m queue.Message) error { calls.Add(1); <-ctx.Done(); return ctx.Err() })
	if _, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(cfg.DefaultQueue).Timeout(80*time.Millisecond).Retry(1)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return s.count(t, "failed") == 1 })
	if calls.Load() != 2 {
		t.Fatal("attempts", calls.Load())
	}
}

// TestTransportRetry keeps application retry counts unchanged on an uncommitted delivery.
func TestTransportRetry(t *testing.T) {
	_, s := fixture(t)
	ctx := t.Context()
	if err := s.Dispatch(ctx, queue.NewJob("invoice").OnQueue(s.name)); err != nil {
		t.Fatal(err)
	}
	c, err := s.take(ctx)
	if err != nil || c == nil {
		t.Fatal("claim", err)
	}
	if err := s.move(ctx, c, "unknown", 0); err == nil {
		t.Fatal("invalid settlement accepted")
	}
	if err := s.move(ctx, c, "release", 0); err != nil {
		t.Fatal(err)
	}
	next, err := s.take(ctx)
	if err != nil || next == nil || next.id != c.id || next.attempt != 0 {
		t.Fatal("retry budget changed", err)
	}
	if err := s.move(ctx, next, "ack", 0); err != nil {
		t.Fatal(err)
	}
}

// TestDrain waits for a handler that has already started, even if the caller's first deadline expires.
func TestDrain(t *testing.T) {
	cfg, s := fixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	q := startQueue(t, cfg, func(ctx context.Context, m queue.Message) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	if _, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(cfg.DefaultQueue)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no delivery")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := q.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected shutdown deadline, got %v", err)
	}
	unblock()
	finish, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	if err := q.Shutdown(finish); err != nil {
		t.Fatal(err)
	}
	if s.count(t, "jobs") != 0 {
		t.Fatal("unfinished claim after drain")
	}
}

// TestRejectInvalidDispatch verifies rejected jobs leave no records behind.
func TestRejectInvalidDispatch(t *testing.T) {
	_, s := fixture(t)
	for _, j := range []queue.Job{queue.NewJob(""), queue.NewJob("invoice"), queue.NewJob("invoice").Retry(-1)} {
		if err := s.Dispatch(t.Context(), j); err == nil {
			t.Fatal("accepted invalid job")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Dispatch(ctx, queue.NewJob("invoice").OnQueue(s.name)); err == nil {
		t.Fatal("accepted cancelled dispatch")
	}
	if s.count(t, "jobs") != 0 {
		t.Fatal("unexpected writes")
	}
}
