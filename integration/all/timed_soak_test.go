//go:build integration

package all_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/goforj/queue"
)

// timedSoakPayload carries the dispatch time across the real transport.
type timedSoakPayload struct {
	ID           int       `json:"id"`
	DispatchedAt time.Time `json:"dispatched_at"`
}

// timedSoakDeliveries tracks unique handler completions independently of producer acknowledgements.
type timedSoakDeliveries struct {
	mu         sync.Mutex
	latencies  map[int]time.Duration
	duplicates int
}

// handle records the first dispatch-to-handler latency and counts redeliveries separately.
func (d *timedSoakDeliveries) handle(_ context.Context, job queue.Job) error {
	started := time.Now()
	var payload timedSoakPayload
	if err := job.Bind(&payload); err != nil {
		return err
	}
	if payload.ID%7 == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if _, seen := d.latencies[payload.ID]; seen {
		d.duplicates++
		return nil
	}
	d.latencies[payload.ID] = started.Sub(payload.DispatchedAt)
	return nil
}

// counts reports progress while handlers are still processing jobs.
func (d *timedSoakDeliveries) counts() (completed, duplicates int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.latencies), d.duplicates
}

// runTimedQueueSoak offers 100 jobs per second, then reconciles every accepted job ID after draining.
func runTimedQueueSoak(t *testing.T, fx scenarioFixture, q QueueRuntime, w runtimeWorkerBackend, duration time.Duration) {
	t.Helper()
	const rate = 100
	const dispatchBudget = 15 * time.Second
	const drainBudget = 2 * time.Minute
	jobType := "job:scenario:timed-soak:" + fx.name
	deliveries := timedSoakDeliveries{latencies: make(map[int]time.Duration)}
	w.Register(jobType, deliveries.handle)
	requireScenarioNoErr(t, "timed_soak_worker_start", w.StartWorkers(t.Context()))

	ticker := time.NewTicker(time.Second / rate)
	defer ticker.Stop()
	started := time.Now()
	deadline := started.Add(duration)
	nextReport := started.Add(time.Minute)
	dispatched, peakBacklog := 0, 0
	var longestDispatch time.Duration
	slowDispatches := 0
	t.Logf("[%s] timed soak started at %s for %s at up to %d jobs/s", fx.name, started.UTC().Format(time.RFC3339), duration, rate)

	for time.Now().Before(deadline) {
		payload := timedSoakPayload{ID: dispatched, DispatchedAt: time.Now()}
		job := newSoakJob(fx, jobType, dispatched, payload)
		ctx, cancel := context.WithTimeout(t.Context(), dispatchBudget)
		err := q.Dispatch(ctx, job)
		cancel()
		elapsed := time.Since(payload.DispatchedAt)
		if err != nil {
			t.Fatalf("[timed_soak_dispatch] job %d on %s after %s: %v", dispatched, fx.name, elapsed.Round(time.Millisecond), err)
		}
		longestDispatch = max(longestDispatch, elapsed)
		if elapsed > 5*time.Second {
			slowDispatches++
		}
		dispatched++

		completed, duplicates := deliveries.counts()
		peakBacklog = max(peakBacklog, dispatched-completed)
		if now := time.Now(); !now.Before(nextReport) {
			t.Logf("[%s] elapsed=%s dispatched=%d completed=%d backlog=%d duplicate_deliveries=%d",
				fx.name, now.Sub(started).Round(time.Second), dispatched, completed, dispatched-completed, duplicates)
			nextReport = now.Add(time.Minute)
		}

		select {
		case <-ticker.C:
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}

	loadingElapsed := time.Since(started)
	drainStarted := time.Now()
	completedAtDrain, _ := deliveries.counts()
	for time.Since(drainStarted) < drainBudget {
		completed, _ := deliveries.counts()
		if completed >= dispatched {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	drainElapsed := time.Since(drainStarted)
	shutdownCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	requireScenarioNoErr(t, "timed_soak_worker_shutdown", w.Shutdown(shutdownCtx))

	deliveries.mu.Lock()
	defer deliveries.mu.Unlock()
	samples := make([]time.Duration, 0, len(deliveries.latencies))
	var immediate, delayed []time.Duration
	for id := 0; id < dispatched; id++ {
		if latency, completed := deliveries.latencies[id]; completed {
			samples = append(samples, latency)
			if id%5 == 0 {
				delayed = append(delayed, latency)
			} else {
				immediate = append(immediate, latency)
			}
		}
	}
	missing := dispatched - len(samples)
	unexpected := len(deliveries.latencies) - len(samples)
	slices.Sort(samples)
	t.Logf("[%s] load=%s jobs=%d rate=%.1f/s peak_backlog=%d backlog_at_drain=%d drain=%s completed=%d missing=%d duplicates=%d unexpected=%d p95_dispatch_to_handler=%s p99_dispatch_to_handler=%s",
		fx.name, loadingElapsed.Round(time.Millisecond), dispatched, float64(dispatched)/loadingElapsed.Seconds(), peakBacklog,
		dispatched-completedAtDrain, drainElapsed.Round(time.Millisecond), len(samples), missing, deliveries.duplicates, unexpected,
		soakPercentile(samples, 95), soakPercentile(samples, 99))
	slices.Sort(immediate)
	slices.Sort(delayed)
	t.Logf("[%s] immediate_p95=%s immediate_p99=%s delayed_p95=%s delayed_p99=%s", fx.name,
		soakPercentile(immediate, 95), soakPercentile(immediate, 99), soakPercentile(delayed, 95), soakPercentile(delayed, 99))
	t.Logf("[%s] longest_dispatch=%s dispatches_over_5s=%d", fx.name, longestDispatch.Round(time.Millisecond), slowDispatches)
	reportScenarioDuration(t, fx.name, "scenario_soak_mixed_load", time.Since(started))
	requireScenarioTrue(t, "timed_soak_dispatched", dispatched > 0, "no jobs dispatched during %s", duration)
	requireScenarioTrue(t, "timed_soak_delivery", missing == 0 && deliveries.duplicates == 0 && unexpected == 0,
		"missing=%d duplicate_deliveries=%d unexpected=%d", missing, deliveries.duplicates, unexpected)
}

// soakPercentile returns the nearest-rank percentile for the sorted latency samples.
func soakPercentile(samples []time.Duration, percentile int) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	return samples[(len(samples)*percentile+99)/100-1].Round(time.Millisecond)
}

// newSoakJob keeps the short smoke scenario and the timed run on the same job mix.
func newSoakJob(fx scenarioFixture, jobType string, id int, payload any) queue.Job {
	job := queue.NewJob(jobType).Payload(payload).OnQueue(fx.queueName)
	if id%5 == 0 {
		job = job.Delay(30 * time.Millisecond)
	}
	if id%6 == 0 {
		timeout := 250 * time.Millisecond
		if fx.forceTimeout {
			timeout = 2 * time.Second
		}
		job = job.Timeout(timeout)
	}
	if id%8 == 0 {
		job = job.Retry(1)
		if fx.supportsBackoff {
			job = job.Backoff(80 * time.Millisecond)
		}
	}
	if id%10 == 0 {
		job = job.UniqueFor(time.Second)
	}
	return job
}
