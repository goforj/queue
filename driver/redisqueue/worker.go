package redisqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"goforj.dev/queue"
	"goforj.dev/queue/busruntime"
	"goforj.dev/queue/queuecore"
)

type worker struct {
	*store
	backoff     func(int) time.Duration
	count       int
	logger      queue.Logger
	observer    queue.Observer
	prepare     func(context.Context, queue.Job) context.Context
	decorate    func(context.Context) context.Context
	mu          sync.RWMutex
	handlers    map[string]queue.Handler
	stop        context.CancelFunc
	done        chan struct{}
	nextWarning atomic.Int64
}

// Register supports handler replacement while workers are taking jobs.
func (w *worker) Register(kind string, h queue.Handler) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.handlers[kind] = h
}

// StartWorkers uses a separate intake context so shutdown can drain active handlers.
func (w *worker) StartWorkers(ctx context.Context) error {
	if err := w.Ready(ctx); err != nil {
		return err
	}
	intake, stop := context.WithCancel(context.Background())
	w.stop = stop
	w.done = make(chan struct{})
	var wg sync.WaitGroup
	// One fallback probe discovers remote work even when local producers never signal.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(min(750*time.Millisecond, w.lease/3))
		defer ticker.Stop()
		for {
			select {
			case <-intake.Done():
				return
			case <-ticker.C:
				w.group.signal()
			}
		}
	}()
	for range w.count {
		wg.Add(1)
		go func() { defer wg.Done(); w.poll(intake) }()
	}
	go func() { wg.Wait(); close(w.done) }()
	return nil
}

// Shutdown lets callers resume waiting after their initial deadline expires.
func (w *worker) Shutdown(ctx context.Context) error {
	if w.stop == nil {
		return nil
	}
	w.stop()
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// poll wakes another consumer on a successful claim so bursts can fill all available slots.
func (w *worker) poll(ctx context.Context) {
	for ctx.Err() == nil {
		c, err := w.group.take(ctx)
		if err == nil && c != nil {
			w.group.signal()
			if err = w.process(c); err == nil {
				continue
			}
		}
		if err != nil && ctx.Err() == nil {
			now := time.Now().Unix()
			previous := w.nextWarning.Load()
			if !errors.Is(err, errLost) && now >= previous && w.nextWarning.CompareAndSwap(previous, now+10) {
				msg := fmt.Sprintf("redigo queue %q: %v", w.name, err)
				if w.logger != nil {
					w.logger.Warn(msg)
				} else {
					log.Print(msg)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-w.group.wake:
		}
	}
}

// process renews ownership until the handler returns. Cancellation is cooperative.
func (w *worker) process(c *claim) error {
	s := c.source
	var e envelope
	if err := json.Unmarshal(c.body, &e); err != nil {
		return s.finish(c, "fail", 0, "invalid envelope")
	}
	w.mu.RLock()
	h := w.handlers[e.Kind]
	w.mu.RUnlock()
	if h == nil {
		return s.finish(c, "fail", 0, "unregistered job type")
	}
	j := queue.NewJob(e.Kind).Payload(e.Data).OnQueue(s.name).Retry(e.Retries)
	j = queue.DriverWithAttempt(queue.DriverWithMetadata(j, e.Metadata), c.attempt)
	ctx, cancel := context.WithTimeout(context.Background(), e.Timeout)
	defer cancel()
	ticker := time.NewTicker(min(time.Second, w.lease/3))
	defer ticker.Stop()
	result := make(chan error, 1)
	go func() {
		// A decorator panic or runtime.Goexit must not strand a renewing lease.
		var outcome error
		returned := false
		defer func() {
			if v := recover(); v != nil {
				outcome = fmt.Errorf("worker panic: %v", v)
			} else if !returned {
				outcome = errors.New("handler exited without returning")
			}
			result <- outcome
		}()
		outcome = w.execute(ctx, h, j, c, e)
		returned = true
	}()
	for {
		select {
		case <-ticker.C:
			err := s.renew(c)
			if err != nil {
				cancel()
				<-result
				return err
			}
		case err := <-result:
			op := "ack"
			var delay time.Duration
			switch busruntime.ClassifyAttempt(busruntime.DeliveryAttempt{Number: c.attempt, MaxRetry: e.Retries}, err) {
			case busruntime.AttemptRetry:
				op = "retry"
				delay = w.backoff(c.attempt)
			case busruntime.AttemptRedeliver:
				op = "release"
				delay = time.Second
			case busruntime.AttemptFailed:
				op = "fail"
			}
			reason := ""
			if err != nil {
				reason = err.Error()
			}
			return s.finish(c, op, delay, reason)
		}
	}
}

// invoke converts handler panics into ordinary retryable failures.
func invoke(ctx context.Context, h queue.Handler, j queue.Job) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("handler panic: %v", v)
		}
	}()
	return h(ctx, j)
}

// retryDelay follows Asynq's quartic retry schedule with jitter, capped before duration overflow.
func retryDelay(attempt int) time.Duration {
	n := int64(min(300, max(0, attempt)))
	return time.Duration(n*n*n*n+15+rand.Int64N(30)*(n+1)) * time.Second
}

// SetHandlerContextPreparer restores propagated values before observers and decorators run.
func (w *worker) SetHandlerContextPreparer(fn func(context.Context, queue.Job) context.Context) {
	w.prepare = fn
}

// SetHandlerContextDecorator receives the runtime decorator before workers start.
func (w *worker) SetHandlerContextDecorator(fn func(context.Context) context.Context) {
	w.decorate = fn
}

// execute supplies lifecycle events only when Queue delegates observation to the Redis driver.
func (w *worker) execute(ctx context.Context, h queue.Handler, j queue.Job, c *claim, e envelope) error {
	if w.prepare != nil {
		ctx = w.prepare(ctx, j)
	}
	if w.decorate != nil {
		if decorated := w.decorate(ctx); decorated != nil {
			ctx = busruntime.PreserveDeliveryContext(ctx, decorated)
		}
	}
	m := queue.ResolveObservedJobMetadataFromJob(j)
	start := time.Now()
	event := queue.Event{
		Layer: queue.EventLayerWorker, Driver: queue.DriverRedis, Queue: c.source.name,
		JobType: m.JobType, JobKey: m.JobKey, DispatchID: m.DispatchID,
		JobID:   m.JobID,
		Attempt: c.attempt, MaxRetry: e.Retries, Time: start,
	}
	if c.attempt > 0 {
		event.Kind = queue.EventProcessRetried
		queuecore.SafeObserve(ctx, w.observer, event)
	}
	event.Kind = queue.EventProcessStarted
	queuecore.SafeObserve(ctx, w.observer, event)
	err := invoke(ctx, h, j)
	// Capture the handler outcome before a slow heartbeat can advance the deadline.
	if err == nil {
		err = ctx.Err()
	}
	event.Time = time.Now()
	event.Duration = event.Time.Sub(start)
	event.Err = err
	event.Kind = queue.EventProcessSucceeded
	if err != nil {
		event.Kind = queue.EventProcessFailed
	}
	queuecore.SafeObserve(ctx, w.observer, event)
	return err
}
