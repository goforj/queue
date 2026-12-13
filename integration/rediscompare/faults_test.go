//go:build rediscompare

package rediscompare

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"goforj.dev/queue"
)

// docker scopes fault injection to containers created inside these tests.
func docker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v %s", args, err, data)
	}
	return strings.TrimSpace(string(data))
}

// disposable starts standalone Redis with an isolated anonymous volume and no external listener.
func disposable(t *testing.T, flags ...string) string {
	t.Helper()
	if os.Getenv("REDIS_TEST_FAULTS") != "1" {
		t.Skip("REDIS_TEST_FAULTS=1 starts private Redis containers")
	}
	id := docker(t, append([]string{"run", "-d", "--pull=never", "-p", "127.0.0.1::6379", "redis:7.4", "redis-server", "--save", "", "--maxmemory-policy", "noeviction"}, flags...)...)
	t.Cleanup(func() { docker(t, "rm", "-fv", id) })
	return id
}

// endpoint waits until Redis has finished replaying any append-only file.
func endpoint(t *testing.T, id string) string {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		if out, err := exec.CommandContext(t.Context(), "docker", "exec", id, "redis-cli", "ping").Output(); err == nil && strings.TrimSpace(string(out)) == "PONG" {
			return docker(t, "port", id, "6379/tcp")
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("Redis did not become ready")
	return ""
}

// openQueue bounds teardown even when a fault interrupts a handler.
func openQueue(t *testing.T, addr, name string) *queue.Queue {
	t.Helper()
	q, err := connect(addr, name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := q.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return q
}

// settled requires Redis to confirm completion after the last handler returns.
func settled(t *testing.T, q *queue.Queue, name string, n int64, timeout time.Duration) {
	t.Helper()
	var c queue.QueueCounters
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); {
		snap, err := q.Stats(t.Context())
		if err == nil {
			c = snap.ByQueue[name]
			if c.Processed == n && c.Active+c.Scheduled+c.Pending+c.Retry+c.Archived == 0 {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("settlement timeout: %+v", c)
}

// TestProcessLoss kills a worker inside a handler and checks the original ID survives redelivery.
func TestProcessLoss(t *testing.T) {
	if child := os.Getenv("REDIS_TEST_CRASH_ADDR"); child != "" {
		q := openQueue(t, child, "crash")
		q.Register("invoice", func(_ context.Context, m queue.Message) error {
			fmt.Println("claimed", m.DispatchID)
			os.Exit(42)
			return nil
		})
		if err := q.StartWorkers(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Second)
		t.Fatal("child missed job")
	}
	id := disposable(t)
	addr := endpoint(t, id)
	q := openQueue(t, addr, "crash")
	res, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue("crash").Payload([]byte("crash")).Retry(0))
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestProcessLoss$")
	child.Env = append(os.Environ(), "REDIS_TEST_CRASH_ADDR="+addr)
	if out, err := child.CombinedOutput(); err == nil || child.ProcessState.ExitCode() != 42 || res.DispatchID == "" || !strings.Contains(string(out), "claimed "+res.DispatchID) {
		t.Fatalf("crash %v %s", err, out)
	}
	started := time.Now()
	var calls atomic.Int64
	q.Register("invoice", func(_ context.Context, m queue.Message) error {
		if m.DispatchID != res.DispatchID || string(m.PayloadBytes()) != "crash" {
			t.Error("identity changed")
		}
		calls.Add(1)
		return nil
	})
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	settled(t, q, "crash", 1, 165*time.Second)
	if calls.Load() != 1 {
		t.Fatalf("recovered %d times", calls.Load())
	}
	t.Logf("%s recovery after process loss %.2fs", q.Driver(), time.Since(started).Seconds())
}

// TestRestart kills Redis after durable dispatch, then checks the entire backlog with a fresh client.
func TestRestart(t *testing.T) {
	id := disposable(t, "--appendonly", "yes", "--appendfsync", "always")
	addr := endpoint(t, id)
	producer, err := connect(addr, "restart")
	if err != nil {
		t.Fatal(err)
	}
	const n = 128
	var seen [n]atomic.Bool
	var ids [n]string
	for i := range n {
		r, err := producer.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue("restart").Payload([]byte{byte(i)}))
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = r.DispatchID
	}
	if err := producer.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	docker(t, "restart", "--time", "0", id)
	q := openQueue(t, endpoint(t, id), "restart")
	q.Register("invoice", func(_ context.Context, m queue.Message) error {
		b := m.PayloadBytes()
		if len(b) != 1 || int(b[0]) >= n || seen[b[0]].Swap(true) || ids[b[0]] != m.DispatchID {
			t.Error("unexpected restart delivery")
		}
		return nil
	})
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	settled(t, q, "restart", n, 20*time.Second)
	for i := range n {
		if !seen[i].Load() {
			t.Fatalf("missing %d", i)
		}
	}
}

// TestPressure forces noeviction write rejection without filling the host's memory.
func TestPressure(t *testing.T) {
	id := disposable(t)
	q := openQueue(t, endpoint(t, id), "pressure")
	var accepted []string
	for i := range 32 {
		r, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue("pressure").Payload([]byte{byte(i)}))
		if err != nil {
			t.Fatal(err)
		}
		accepted = append(accepted, r.DispatchID)
	}
	if docker(t, "exec", id, "redis-cli", "config", "set", "maxmemory", "1") != "OK" {
		t.Fatal("cannot lower memory limit")
	}
	_, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue("pressure").Payload([]byte{32}))
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "oom") {
		t.Fatalf("expected explicit OOM, got %v", err)
	}
	if docker(t, "exec", id, "redis-cli", "config", "set", "maxmemory", "0") != "OK" {
		t.Fatal("cannot restore memory limit")
	}
	var seen [32]atomic.Bool
	q.Register("invoice", func(_ context.Context, m queue.Message) error {
		b := m.PayloadBytes()
		if len(b) != 1 || int(b[0]) >= len(accepted) || seen[b[0]].Swap(true) || accepted[b[0]] != m.DispatchID {
			t.Error("lost identity, duplicate, or rejected job delivered")
		}
		return nil
	})
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	settled(t, q, "pressure", 32, 15*time.Second)
	for i := range seen {
		if !seen[i].Load() {
			t.Fatalf("missing %d", i)
		}
	}
}

// TestInterruptedAck stalls Redis between a simulated external effect and acknowledgement.
// The handler's idempotency key must survive a possible second execution.
func TestInterruptedAck(t *testing.T) {
	interrupted(t, false)
}

// TestInterruptedRenewal holds a live handler across a Redis pause shorter than its lease.
func TestInterruptedRenewal(t *testing.T) {
	interrupted(t, true)
}

// interrupted detects duplicate execution even when Redis only records one successful attempt.
func interrupted(t *testing.T, duringHandler bool) {
	t.Helper()
	id := disposable(t)
	q := openQueue(t, endpoint(t, id), "stall")
	res, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue("stall").Retry(1))
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	q.Register("invoice", func(ctx context.Context, m queue.Message) error {
		if m.DispatchID == "" || m.DispatchID != res.DispatchID {
			t.Error("dispatch identity changed")
		}
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("handler not started")
	}
	if docker(t, "exec", id, "redis-cli", "client", "pause", "5500", "all") != "OK" {
		t.Fatal("pause failed")
	}
	if duringHandler {
		time.Sleep(6 * time.Second)
	}
	close(release)
	if !duringHandler {
		time.Sleep(6 * time.Second)
	}
	settled(t, q, "stall", 1, 155*time.Second)
	t.Logf("%s handler calls after Redis pause: %d", q.Driver(), calls.Load())
	if calls.Load() != 1 {
		t.Fatalf("brief Redis stall re-executed the handler %d times", calls.Load())
	}
}
