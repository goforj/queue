//go:build rediscompare

package rediscompare

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"goforj.dev/queue"
)

// TestDeliveryContract exercises automatic retries without forcing them through an admin API.
func TestDeliveryContract(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR")
	}
	name := fmt.Sprintf("delivery%d", time.Now().UnixNano())
	q := openQueue(t, addr, name)
	ctx := t.Context()
	var attempts [4]atomic.Int32
	var ids [4]string
	jobs := []queue.Job{
		queue.NewJob("invoice").Retry(1),
		queue.NewJob("invoice").Retry(3),
		queue.NewJob("invoice").Retry(0),
		queue.NewJob("invoice").Delay(3 * time.Second),
	}
	start := time.Now()
	for i, j := range jobs {
		result, err := q.Dispatch(t.Context(), j.OnQueue(name).Payload([]byte{byte(i)}))
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = result.DispatchID
	}
	q.Register("invoice", func(_ context.Context, m queue.Message) error {
		b := m.PayloadBytes()
		if len(b) != 1 || int(b[0]) >= len(ids) || ids[b[0]] != m.DispatchID {
			t.Error("identity changed")
			return queue.Permanent(errors.New("bad message"))
		}
		n := attempts[b[0]].Add(1)
		switch b[0] {
		case 0:
			if n == 1 {
				return errors.New("transient")
			}
		case 1:
			return queue.Permanent(errors.New("permanent"))
		case 2:
			return errors.New("exhausted")
		case 3:
			if time.Since(start) < 2*time.Second {
				t.Error("early delivery")
			}
		}
		return nil
	})
	if err := q.StartWorkers(ctx); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(80 * time.Second); ; {
		snap, err := q.Stats(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c := snap.ByQueue[name]
		if c.Pending+c.Active+c.Retry+c.Scheduled == 0 && c.Archived == 2 && attempts[0].Load() == 2 && attempts[3].Load() == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("state %+v calls %d %d %d %d", c, attempts[0].Load(), attempts[1].Load(), attempts[2].Load(), attempts[3].Load())
		}
		time.Sleep(200 * time.Millisecond)
	}
	for i, n := range []int32{2, 1, 1, 1} {
		if attempts[i].Load() != n {
			t.Fatalf("job %d: %d attempts", i, attempts[i].Load())
		}
	}
	archived, err := q.ListJobs(ctx, queue.ListJobsOptions{Queue: name, State: queue.JobStateArchived})
	if err != nil || len(archived.Jobs) != 2 {
		t.Fatal(archived, err)
	}
	for _, job := range archived.Jobs {
		if job.LastError == "" {
			t.Error("missing archived error")
		}
	}
}

// TestCompetingProducers dispatches the same logical job from independent queue handles.
func TestCompetingProducers(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR")
	}
	name := fmt.Sprintf("unique%d", time.Now().UnixNano())
	a, b := openQueue(t, addr, name), openQueue(t, addr, name)
	var accepted, duplicates atomic.Int64
	var wg sync.WaitGroup
	for i := range 32 {
		q := []*queue.Queue{a, b}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := q.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(name).Payload([]byte("same")).UniqueFor(time.Minute))
			switch {
			case err == nil:
				accepted.Add(1)
			case errors.Is(err, queue.ErrDuplicate):
				duplicates.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 1 || duplicates.Load() != 31 {
		t.Fatal(accepted.Load(), duplicates.Load())
	}
	jobs, err := a.ListJobs(t.Context(), queue.ListJobsOptions{Queue: name, State: queue.JobStatePending})
	if err != nil || len(jobs.Jobs) != 1 {
		t.Fatal(jobs, err)
	}
	if err := a.ClearQueue(t.Context(), name); err != nil {
		t.Fatal(err)
	}
}

// TestRetryDefaults checks that the Queue default matches an explicit zero retry budget.
func TestRetryDefaults(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR")
	}
	name := fmt.Sprintf("defaults%d", time.Now().UnixNano())
	q := openQueue(t, addr, name)
	for _, j := range []queue.Job{queue.NewJob("implicit"), queue.NewJob("explicit").Retry(0)} {
		if _, err := q.Dispatch(t.Context(), j.OnQueue(name)); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := q.ListJobs(t.Context(), queue.ListJobsOptions{Queue: name, State: queue.JobStatePending})
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]int{}
	for _, j := range jobs.Jobs {
		values[j.Type] = j.MaxRetry
	}
	t.Logf("retry limits %v", values)
	_, implicit := values["implicit"]
	_, explicit := values["explicit"]
	if len(jobs.Jobs) != 2 || !implicit || !explicit || values["implicit"] != 0 || values["explicit"] != 0 {
		t.Error("unexpected retry defaults")
	}
}
