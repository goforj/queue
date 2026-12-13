package redisqueue

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"goforj.dev/queue"
)

// lostReply simulates a transport failure on either side of Redis committing a transition.
type lostReply struct {
	redis.ConnWithContext
	armed     bool
	committed bool
	calls     int
}

// DoContext drops one script response while leaving the server state observable.
func (c *lostReply) DoContext(ctx context.Context, cmd string, args ...any) (any, error) {
	if cmd != "EVALSHA" && cmd != "EVAL" {
		return c.ConnWithContext.DoContext(ctx, cmd, args...)
	}
	c.calls++
	if c.armed && !c.committed {
		c.armed = false
		return nil, io.ErrUnexpectedEOF
	}
	v, err := c.ConnWithContext.DoContext(ctx, cmd, args...)
	if c.armed && err == nil {
		c.armed = false
		return nil, io.EOF
	}
	return v, err
}

// TestSettlementReplyLoss verifies a retry cannot increment counters twice or reschedule a job twice.
func TestSettlementReplyLoss(t *testing.T) {
	for _, committed := range []bool{false, true} {
		_, s := fixture(t)
		dial := s.pool.DialContext
		var conn *lostReply
		s.pool.DialContext = func(ctx context.Context) (redis.Conn, error) {
			c, err := dial(ctx)
			if err != nil {
				return nil, err
			}
			conn = &lostReply{ConnWithContext: c.(redis.ConnWithContext), committed: committed}
			return conn, nil
		}
		if err := s.Dispatch(t.Context(), queue.NewJob("invoice").OnQueue(s.name)); err != nil {
			t.Fatal(err)
		}
		c, err := s.take(t.Context())
		if err != nil || c == nil {
			t.Fatal("claim", err)
		}
		conn.armed = true
		conn.calls = 0
		err = s.finish(c, "retry", time.Minute, "temporary")
		if (committed && !errors.Is(err, errLost)) || (!committed && err != nil) || conn.calls < 2 || conn.armed {
			t.Fatalf("committed=%t calls=%d err=%v", committed, conn.calls, err)
		}
		stats, err := s.Stats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if q := stats.ByQueue[s.name]; q.Retry != 1 || q.Active != 0 || q.Failed != 1 {
			t.Fatalf("incorrect settlement %+v", q)
		}
	}
}

// TestRetryBudget prevents outages from blocking shutdown indefinitely and excludes Redis command errors.
func TestRetryBudget(t *testing.T) {
	s := &store{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, context.DeadlineExceeded, errLost, redis.Error("OOM")} {
		if got := s.retryTransition(ctx, &claim{}, "ack", 0, "", err); got != err {
			t.Fatalf("lost original error %v: %v", err, got)
		}
	}
}

// TestPoolExhaustion bounds settlement even when no connection becomes available to write the first request.
func TestPoolExhaustion(t *testing.T) {
	_, s := fixture(t)
	s.pool.MaxActive = 1
	held := s.pool.Get()
	defer held.Close()
	if err := held.Err(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.finish(&claim{}, "ack", 0, "") }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("pool wait: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("settlement waited indefinitely for a connection")
	}
}
