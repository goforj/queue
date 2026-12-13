package redisqueue

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gomodule/redigo/redis"
	"goforj.dev/queue"
)

type group struct {
	wake            chan struct{}
	byName          map[string]*store
	stores          []*store
	mu              sync.Mutex
	weights, credit []int64
	total           int64
}

// newGroup shares one pool across physical queues. Each queue owns its own Redis state.
func newGroup(pool *redis.Pool, name string, cfg Config) (*store, error) {
	weights := make(map[string]int)
	for raw, weight := range cfg.Queues {
		if strings.TrimSpace(raw) == "" || weight <= 0 {
			return nil, fmt.Errorf("invalid queue weight %q=%d", raw, weight)
		}
		key := queue.PhysicalQueueName(name, raw)
		if _, ok := weights[key]; ok {
			return nil, fmt.Errorf("duplicate physical queue %q", key)
		}
		weights[key] = weight
	}
	if len(weights) == 0 {
		weights[name] = 1
	} else if _, ok := weights[name]; !ok {
		// Producers can still address the default queue when this worker only consumes named queues.
		weights[name] = 0
	}
	g := &group{wake: make(chan struct{}, 1), byName: make(map[string]*store)}
	names := make([]string, 0, len(weights))
	for n := range weights {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		s := g.target(pool, n, cfg.Lease, cfg.ArchiveLimit)
		g.byName[n] = s
		if weights[n] == 0 {
			continue
		}
		g.stores = append(g.stores, s)
		g.weights = append(g.weights, int64(weights[n]))
		g.credit = append(g.credit, 0)
		if int64(weights[n]) > (1<<61)-g.total {
			return nil, fmt.Errorf("total queue weight too large")
		}
		g.total += int64(weights[n])
	}
	return g.byName[name], nil
}

// target constructs a physical queue without altering worker subscriptions.
func (g *group) target(pool *redis.Pool, n string, lease time.Duration, limit int) *store {
	p := "forj:queue:v1:{" + hex.EncodeToString([]byte(n)) + "}:"
	s := &store{pool: pool, name: n, prefix: p, group: g, lease: lease, limit: limit}
	for _, suffix := range []string{"seq", "jobs", "due", "owners", "attempts", "failed", "errors", "paused", "history", "states", "pending", "scheduled", "active", "retry", "archived"} {
		s.keys = append(s.keys, p+suffix)
	}
	s.keys = s.keys[:len(s.keys):len(s.keys)]

	return s
}

// lookup never adds producer targets to the worker's configured subscriptions.
func (s *store) lookup(name string) (*store, error) {
	if name == "" {
		return s, nil
	}
	other, ok := s.group.byName[name]
	if !ok && strings.TrimSpace(name) != "" {
		return s.group.target(s.pool, name, s.lease, s.limit), nil
	}
	if !ok {
		return nil, fmt.Errorf("unknown queue %q", name)
	}
	return other, nil
}

// first uses smooth weighted round robin without holding a mutex across Redis calls.
func (g *group) first() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	best := 0
	for i, weight := range g.weights {
		g.credit[i] += weight
		if g.credit[i] > g.credit[best] {
			best = i
		}
	}
	g.credit[best] -= g.total
	return best
}

// take falls through to other queues when the preferred queue is paused or empty.
func (g *group) take(ctx context.Context) (*claim, error) {
	start := g.first()
	for i := range g.stores {
		s := g.stores[(start+i)%len(g.stores)]
		c, err := s.take(ctx)
		if c != nil || err != nil {
			return c, err
		}
	}
	return nil, nil
}

// signal coalesces local work hints. Redis remains authoritative across processes and restarts.
func (g *group) signal() {
	select {
	case g.wake <- struct{}{}:
	default:
	}
}
