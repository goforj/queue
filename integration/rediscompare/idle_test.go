//go:build rediscompare

package rediscompare

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"goforj.dev/queue"
)

// commandCount measures server work including commands issued inside scripts.
func commandCount(t *testing.T, id string) int64 {
	t.Helper()
	info := docker(t, "exec", id, "redis-cli", "info", "stats")
	for _, line := range strings.Split(info, "\n") {
		var n int64
		if _, err := fmt.Sscanf(line, "total_commands_processed:%d", &n); err == nil {
			return n
		}
	}
	t.Fatal("missing Redis command count")
	return 0
}

// TestIdle measures the polling cost and wakeup delay on a private server with an empty queue.
func TestIdle(t *testing.T) {
	id := disposable(t)
	q := openQueue(t, endpoint(t, id), "idle")
	arrivals := make(chan time.Time, 12)
	q.Register("probe", func(context.Context, queue.Message) error { arrivals <- time.Now(); return nil })
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	before := commandCount(t, id)
	start := time.Now()
	time.Sleep(10 * time.Second)
	rate := float64(commandCount(t, id)-before-1) / time.Since(start).Seconds()
	var delays []time.Duration
	for i := range 12 {
		time.Sleep(time.Duration(600+(i*139)%401) * time.Millisecond)
		sent := time.Now()
		if _, err := q.Dispatch(t.Context(), queue.NewJob("probe").OnQueue("idle")); err != nil {
			t.Fatal(err)
		}
		select {
		case arrived := <-arrivals:
			delays = append(delays, arrived.Sub(sent))
		case <-time.After(5 * time.Second):
			t.Fatal("idle worker missed probe")
		}
	}
	settled(t, q, "idle", 12, 5*time.Second)
	slices.Sort(delays)
	t.Logf("driver=%s Redis commands/s while idle=%.1f dispatch to handler median=%v max=%v", q.Driver(), rate, (delays[5]+delays[6])/2, delays[11])
}
