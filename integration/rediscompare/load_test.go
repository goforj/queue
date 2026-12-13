//go:build rediscompare

package rediscompare

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"goforj.dev/queue"
)

// loadParam bounds the memory and concurrency of explicitly requested stress tests.
func loadParam(t *testing.T, name string, fallback, limit int) int {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > limit {
		t.Fatalf("invalid %s=%q", name, value)
	}
	return n
}

// payload embeds a sequence number and deterministic non-text bytes so a count alone cannot hide corruption.
func payload(i, n int) []byte {
	b := make([]byte, n)
	binary.LittleEndian.PutUint64(b, uint64(i))
	for j := 8; j < n; j++ {
		b[j] = byte(i*31 + j*13)
	}
	return b
}

// TestLoad measures concurrent production through confirmed settlement with a bounded outstanding backlog.
func TestLoad(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" || os.Getenv("REDIS_TEST_JOBS") == "" {
		t.Skip("requires REDIS_TEST_ADDR and REDIS_TEST_JOBS")
	}
	total := loadParam(t, "REDIS_TEST_JOBS", 10000, 2000000)
	producers := loadParam(t, "REDIS_TEST_PRODUCERS", 12, 64)
	size := loadParam(t, "REDIS_TEST_BYTES", 256, 65536)
	if size < 8 {
		t.Fatal("payload must hold a sequence number")
	}
	window := min(total, loadParam(t, "REDIS_TEST_WINDOW", 8192, 65536))
	name := fmt.Sprintf("load%d", time.Now().UnixNano())
	q, err := connect(addr, name)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	defer func() {
		shutdown, c := context.WithTimeout(context.Background(), 20*time.Second)
		defer c()
		if err := q.Shutdown(shutdown); err != nil {
			t.Error(err)
		}
	}()
	started := make([]atomic.Int64, total)
	seen := make([]atomic.Bool, total)
	sent, got := make([]string, total), make([]string, total)
	enqueue, delivery := make([]int64, total), make([]int64, total)
	var next, delivered, duplicates atomic.Int64
	slots := make(chan struct{}, window)
	var first sync.Once
	fail := func(format string, args ...any) { first.Do(func() { t.Errorf(format, args...); cancel() }) }
	start := time.Now()
	q.Register("load", func(_ context.Context, m queue.Message) error {
		b := m.PayloadBytes()
		if len(b) != size || binary.LittleEndian.Uint64(b) >= uint64(total) {
			fail("invalid delivery size or sequence")
			return nil
		}
		i := int(binary.LittleEndian.Uint64(b))
		if !bytes.Equal(b, payload(i, size)) || m.DispatchID == "" {
			fail("corruption at %d", i)
			return nil
		}
		if seen[i].Swap(true) {
			duplicates.Add(1)
			return nil
		}
		delivery[i] = time.Since(start).Nanoseconds() - started[i].Load()
		got[i] = m.DispatchID
		<-slots
		delivered.Add(1)
		return nil
	})
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err = q.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range producers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= total {
					return
				}
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					return
				}
				j := queue.NewJob("load").Payload(payload(i, size)).OnQueue(name).Retry(2)
				started[i].Store(time.Since(start).Nanoseconds())
				result, err := q.Dispatch(ctx, j)
				if err != nil {
					fail("dispatch %d: %v", i, err)
					return
				}
				sent[i] = result.DispatchID
				enqueue[i] = time.Since(start).Nanoseconds() - started[i].Load()
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	last := int64(0)
	stalled := time.Now()
	for delivered.Load() < int64(total) && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
		n := delivered.Load()
		if n != last {
			last = n
			stalled = time.Now()
		}
		if time.Since(stalled) > 75*time.Second {
			fail("stalled at %d of %d", n, total)
		}
	}
	<-done
	if ctx.Err() != nil {
		t.Fatalf("%v after %d deliveries", ctx.Err(), delivered.Load())
	}
	for deadline := time.Now().Add(20 * time.Second); ; {
		snapshot, err := q.Stats(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c := snapshot.ByQueue[name]
		if c.Pending+c.Scheduled+c.Active+c.Retry+c.Archived == 0 && c.Processed == int64(total) && c.Failed == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("unsettled %+v", c)
		}
		time.Sleep(10 * time.Millisecond)
	}
	elapsed := time.Since(start)
	runtime.ReadMemStats(&after)
	for i := range total {
		if sent[i] == "" || got[i] != sent[i] {
			t.Fatalf("ID mismatch %d", i)
		}
	}
	if duplicates.Load() != 0 {
		t.Fatalf("duplicates %d", duplicates.Load())
	}
	slices.Sort(enqueue)
	slices.Sort(delivery)
	t.Logf("driver=%s jobs=%d bytes=%d producers=%d workers=%d window=%d seconds=%.2f settled/s=%.0f enqueue_p50_us=%d enqueue_p99_us=%d delivery_p99_ms=%.2f allocated_B/job=%d duplicates=%d", q.Driver(), total, size, producers, workers, window, elapsed.Seconds(), float64(total)/elapsed.Seconds(), enqueue[total/2]/1000, enqueue[total*99/100]/1000, float64(delivery[total*99/100])/1e6, (after.TotalAlloc-before.TotalAlloc)/uint64(total), duplicates.Load())
}
