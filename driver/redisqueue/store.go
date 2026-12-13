// Package redisqueue provides a standalone Redis transport for GoForj Queue.
// Its keys are independent of Asynq, so existing jobs require their original workers.
package redisqueue

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/gomodule/redigo/redis"
	"goforj.dev/queue"
	"goforj.dev/queue/internal/driverbridge"
	"goforj.dev/queue/queueconfig"
	"goforj.dev/queue/queuecore"
)

// Config selects the default queue, worker subscriptions and standalone Redis connection.
type Config struct {
	queueconfig.DriverBaseConfig
	Addr               string
	Queues             map[string]int
	Username, Password string
	DB                 int
	TLS                *tls.Config
	ArchiveLimit       int
	Lease              time.Duration
}

// New connects Queue to a standalone Redis endpoint with default settings.
// @group Constructors
//
// Example: connect a standalone Redis worker
//
//	q, err := redisqueue.New("127.0.0.1:6379", queue.WithWorkers(8))
//	if err != nil {
//	    return
//	}
//	defer q.Shutdown(context.Background())
func New(addr string, opts ...queue.Option) (*queue.Queue, error) {
	return NewWithConfig(Config{Addr: addr}, opts...)
}

// NewWithConfig configures producers and workers using Queue's Redis dispatch contract.
// @group Constructors
//
// Example: subscribe to two weighted queues
//
//	q, err := redisqueue.NewWithConfig(redisqueue.Config{
//	    Addr: "127.0.0.1:6379",
//	    Queues: map[string]int{"invoices": 3, "reports": 1},
//	}, queue.WithWorkers(8))
//	if err != nil {
//	    return
//	}
//	defer q.Shutdown(context.Background())
func NewWithConfig(cfg Config, opts ...queue.Option) (*queue.Queue, error) {
	return newQueue(cfg, retryDelay, opts...)
}

// newQueue accepts a retry schedule so tests can exercise retries without minute-long sleeps.
func newQueue(cfg Config, backoff func(int) time.Duration, opts ...queue.Option) (*queue.Queue, error) {
	s, err := open(cfg)
	if err != nil {
		return nil, err
	}
	observer := driverbridge.NewObserverSink(cfg.Observer)
	q, err := driverbridge.NewQueueFromDriver(queue.Config{Driver: s.Driver(), DefaultQueue: s.name, Logger: cfg.Logger}, observer, s, func(n int) (any, error) {
		return &worker{store: s, backoff: backoff, observer: observer, logger: cfg.Logger, count: n, handlers: make(map[string]queue.Handler)}, nil
	}, opts...)
	if err != nil {
		_ = s.pool.Close()
	}
	return q, err
}

// registryKey indexes physical queues shared by standalone Redis clients.
const registryKey = "forj:queue:v1:queues"

type store struct {
	pool         *redis.Pool
	name, prefix string
	lease        time.Duration
	limit        int
	group        *group
	keys         []any
}

type envelope struct {
	Kind     string
	Data     []byte
	Metadata queue.DriverJobMetadata
	Retries  int
	Timeout  time.Duration
}

type claim struct {
	source    *store
	id, token string
	attempt   int
	body      []byte
}

// open confines all Lua keys to the selected queue and bounds stalled socket calls.
func open(cfg Config) (*store, error) {
	if strings.TrimSpace(cfg.Addr) == "" {
		return nil, errors.New("redis addr is required")
	}
	if cfg.Lease == 0 {
		cfg.Lease = time.Minute
	}
	if cfg.Lease < 150*time.Millisecond {
		return nil, errors.New("lease must be at least 150ms")
	}
	if cfg.ArchiveLimit < 0 || cfg.DB < 0 {
		return nil, errors.New("invalid archive limit or Redis database")
	}
	if cfg.ArchiveLimit == 0 {
		cfg.ArchiveLimit = 1000
	}
	name := queuecore.NormalizeQueueName(strings.TrimSpace(cfg.DefaultQueue))
	pool := &redis.Pool{
		MaxIdle: 16, MaxActive: 64, Wait: true, IdleTimeout: time.Minute,
		DialContext: func(ctx context.Context) (redis.Conn, error) {
			return redis.DialContext(ctx, "tcp", cfg.Addr,
				redis.DialUsername(cfg.Username), redis.DialPassword(cfg.Password),
				redis.DialDatabase(cfg.DB), redis.DialUseTLS(cfg.TLS != nil),
				redis.DialTLSConfig(cfg.TLS),
				redis.DialConnectTimeout(2*time.Second),
				redis.DialReadTimeout(2*time.Second),
				redis.DialWriteTimeout(2*time.Second),
			)
		},
	}
	return newGroup(pool, name, cfg)
}

// Driver preserves Redis telemetry labels for existing Queue consumers.
func (s *store) Driver() queue.Driver { return queue.DriverRedis }

// Shutdown releases connections after the runtime has drained the worker.
func (s *store) Shutdown(context.Context) error { return s.pool.Close() }

// Ready checks the configured endpoint without changing job state.
func (s *store) Ready(ctx context.Context) error {
	c, err := s.pool.GetContext(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = redis.DoContext(c, ctx, "PING")
	return err
}

// run returns each connection before executing application code.
func (s *store) run(ctx context.Context, script *redis.Script, args ...any) (any, error) {
	c, err := s.pool.GetContext(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return script.DoContext(ctx, c, append(s.keys, args...)...)
}

// Dispatch commits the logical deduplication claim and job in the same Redis operation.
func (s *store) Dispatch(ctx context.Context, j queue.Job) error {
	if strings.TrimSpace(j.Type) == "" {
		return errors.New("redis job type must contain one or more characters")
	}
	if err := queuecore.ValidateDriverJob(j); err != nil {
		return err
	}
	o := queuecore.DriverOptions(j)

	if strings.TrimSpace(o.QueueName) == "" {
		return errors.New("job queue is required")
	}
	if o.UniqueTTL > 0 && o.UniqueTTL < time.Second {
		return errors.New("redis unique ttl must be >= 1s")
	}
	if o.MaxRetry != nil && *o.MaxRetry > 2147483646 {
		return errors.New("redis retry must be <= 2147483646")
	}
	if o.Backoff != nil && *o.Backoff > 0 {
		return queuecore.ErrBackoffUnsupported
	}
	if o.QueueName != s.name {
		other, err := s.lookup(o.QueueName)
		if err != nil {
			return err
		}
		s = other
	}
	e := envelope{Kind: j.Type, Data: j.PayloadBytes(), Metadata: queue.DriverMetadata(j), Timeout: 30 * time.Second}
	if o.MaxRetry != nil {
		e.Retries = *o.MaxRetry
	}
	if o.Timeout != nil && *o.Timeout > 0 {
		e.Timeout = *o.Timeout
	}

	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	p := s.prefix
	key := p + "unique:"
	if o.UniqueTTL > 0 {
		key += queuecore.UniqueKey(j, s.name)
	}
	state := "pending"
	if o.Delay > 0 {
		state = "scheduled"
	}
	c, err := s.pool.GetContext(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	ok, err := redis.Int(enqueue.DoContext(ctx, c,
		p+"seq", p+"jobs", p+"due", p+"states", p+state, key, registryKey,
		body, millis(o.Delay), millis(o.UniqueTTL), hex.EncodeToString([]byte(s.name)), s.name, state,
	))
	if err == nil && ok == 0 {
		return queue.ErrDuplicate
	}
	if err == nil && o.Delay <= 0 {
		s.group.signal()
	}
	return err
}

// millis rounds positive sub-millisecond delays up to Redis's minimum precision.
func millis(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return 1 + (d - 1).Milliseconds()
}

// take assigns a fresh ownership token even when recovering a crashed worker's job.
func (s *store) take(ctx context.Context) (*claim, error) {
	var key [16]byte
	rand.Read(key[:])
	c := &claim{source: s, token: hex.EncodeToString(key[:])}
	values, err := redis.Values(s.run(ctx, reserve, c.token, millis(s.lease)))
	if errors.Is(err, redis.ErrNil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, err = redis.Scan(values, &c.id, &c.body, &c.attempt)
	return c, err
}

var errLost = errors.New("lease expired or reassigned")

// move rejects stale heartbeats and settlements with the same ownership check.
func (s *store) move(ctx context.Context, c *claim, op string, delay time.Duration) error {
	return s.settle(ctx, c, op, delay, "")
}

// settle records the last handler error with the state change.
func (s *store) settle(ctx context.Context, c *claim, op string, delay time.Duration, reason string) error {
	if len(reason) > 1024 {
		reason = reason[:1024]
	}
	ok, err := redis.Int(s.run(ctx, transition, c.id, c.token, op, millis(delay), reason, s.limit))
	if err == nil && ok == 0 {
		return errLost
	}
	return err
}

// finish retries a lost transport reply without calling the handler again. Redis accepts
// one transition per lease token, even when the first reply was lost after commit.
func (s *store) finish(c *claim, op string, delay time.Duration, reason string) error {
	ctx, cancel := context.WithTimeout(context.Background(), min(s.lease/2, 30*time.Second))
	defer cancel()
	err := s.settle(ctx, c, op, delay, reason)
	if err == nil {
		return nil
	}
	return s.retryTransition(ctx, c, op, delay, reason, err)
}

// renew limits recovery to half the lease so a failed heartbeat can still cancel the handler.
func (s *store) renew(c *claim) error {
	ctx, cancel := context.WithTimeout(context.Background(), min(s.lease/2, 30*time.Second))
	defer cancel()
	err := s.move(ctx, c, "renew", s.lease)
	if err == nil {
		return nil
	}
	return s.retryTransition(ctx, c, "renew", s.lease, "", err)
}

// retryTransition reuses the original owner token. Only transport errors can hide a successful write.
func (s *store) retryTransition(ctx context.Context, c *claim, op string, delay time.Duration, reason string, err error) error {
	for pause := 50 * time.Millisecond; ; pause = min(pause*2, 500*time.Millisecond) {
		var transport net.Error
		if !errors.As(err, &transport) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
		err = s.settle(ctx, c, op, delay, reason)
		if err == nil {
			return nil
		}
	}
}
