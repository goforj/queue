//go:build rediscompare

package rediscompare

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"goforj.dev/queue"
)

// TestPromotion fences the old primary after a replication barrier, then consumes the backlog on a promoted replica.
func TestPromotion(t *testing.T) {
	if os.Getenv("REDIS_TEST_FAULTS") != "1" {
		t.Skip("requires REDIS_TEST_FAULTS=1")
	}
	replica := docker(t, "run", "-d", "--pull=never", "-p", "127.0.0.1::6379", "-p", "127.0.0.1::6380", "redis:7.4", "redis-server", "--save", "", "--replicaof", "127.0.0.1", "6380")
	t.Cleanup(func() { docker(t, "rm", "-fv", replica) })
	addr := endpoint(t, replica)
	primary := docker(t, "run", "-d", "--pull=never", "--network", "container:"+replica, "redis:7.4", "redis-server", "--port", "6380", "--save", "", "--repl-diskless-sync-delay", "0")
	t.Cleanup(func() { docker(t, "rm", "-fv", primary) })
	for until := time.Now().Add(15 * time.Second); ; {
		if out, err := exec.CommandContext(t.Context(), "docker", "exec", replica, "redis-cli", "-p", "6380", "ping").Output(); err == nil && strings.TrimSpace(string(out)) == "PONG" {
			break
		}
		if time.Now().After(until) {
			t.Fatal("primary unavailable")
		}
		time.Sleep(100 * time.Millisecond)
	}
	q := openQueue(t, docker(t, "port", replica, "6380/tcp"), "promote")
	const n = 128
	var ids [n]string
	for i := range n {
		r, err := q.Dispatch(t.Context(), queue.NewJob("event").OnQueue("promote").Payload([]byte{byte(i)}))
		if err != nil || r.DispatchID == "" {
			t.Fatal("dispatch", err)
		}
		ids[i] = r.DispatchID
	}
	if docker(t, "exec", replica, "redis-cli", "-p", "6380", "set", "barrier", "replicated") != "OK" {
		t.Fatal("could not create replication barrier")
	}
	for until := time.Now().Add(20 * time.Second); ; {
		if docker(t, "exec", replica, "redis-cli", "get", "barrier") == "replicated" {
			break
		}
		if time.Now().After(until) {
			t.Fatal("replica did not catch up")
		}
		time.Sleep(100 * time.Millisecond)
	}
	docker(t, "kill", primary)
	if docker(t, "exec", replica, "redis-cli", "replicaof", "no", "one") != "OK" {
		t.Fatal("promotion failed")
	}
	recovered := openQueue(t, addr, "promote")
	var seen [n]atomic.Bool
	recovered.Register("event", func(_ context.Context, m queue.Message) error {
		b := m.PayloadBytes()
		if len(b) != 1 || int(b[0]) >= n || ids[b[0]] != m.DispatchID || seen[b[0]].Swap(true) {
			t.Error("invalid promoted delivery")
		}
		return nil
	})
	if err := recovered.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	settled(t, recovered, "promote", n, 20*time.Second)
	for i := range n {
		if !seen[i].Load() {
			t.Fatalf("lost job %d", i)
		}
	}
}

// TestLongStall models a committed side effect during a sustained Redis interruption.
func TestLongStall(t *testing.T) {
	id := disposable(t)
	q := openQueue(t, endpoint(t, id), "long")
	r, err := q.Dispatch(t.Context(), queue.NewJob("event").OnQueue("long").Retry(0))
	if err != nil || r.DispatchID == "" {
		t.Fatal("dispatch", err)
	}
	var calls, effects atomic.Int32
	var committed atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	q.Register("event", func(ctx context.Context, m queue.Message) error {
		if m.DispatchID != r.DispatchID {
			t.Error("redelivery changed idempotency key")
		}
		calls.Add(1)
		if committed.CompareAndSwap(false, true) {
			effects.Add(1)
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
		t.Fatal("handler never started")
	}
	if docker(t, "exec", id, "redis-cli", "client", "pause", "20000", "all") != "OK" {
		t.Fatal("pause failed")
	}
	close(release)
	time.Sleep(20 * time.Second)
	settled(t, q, "long", 1, 165*time.Second)
	t.Logf("handler calls=%d simulated idempotent effects=%d", calls.Load(), effects.Load())
	if effects.Load() != 1 || calls.Load() < 1 || calls.Load() > 2 || (os.Getenv("INTEGRATION_REDIS_DRIVER") == "redis" && calls.Load() != 1) {
		t.Fatal("unexpected recovery")
	}
}
