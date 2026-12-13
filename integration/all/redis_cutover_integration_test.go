//go:build integration

package all_test

import (
	"context"
	"testing"
	"time"

	"goforj.dev/queue"
	"goforj.dev/queue/driver/asynqqueue"
	"goforj.dev/queue/driver/redisqueue"
	"goforj.dev/queue/integration/testenv"
	"goforj.dev/queue/queueconfig"
)

// TestRedisDriverCutover keeps old consumers alive during a switch and routes new work back during rollback.
func TestRedisDriverCutover(t *testing.T) {
	if !integrationBackendEnabled(testenv.BackendRedis) {
		t.Skip("redis integration backend not selected")
	}
	name := uniqueQueueName("cutover")
	base := queueconfig.DriverBaseConfig{DefaultQueue: name}
	old, err := asynqqueue.NewWithConfig(asynqqueue.Config{DriverBaseConfig: base, Addr: integrationRedis.addr}, queue.WithWorkers(2))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Shutdown(context.Background())
	next, err := redisqueue.NewWithConfig(redisqueue.Config{DriverBaseConfig: base, Addr: integrationRedis.addr}, queue.WithWorkers(2))
	if err != nil {
		t.Fatal(err)
	}
	defer next.Shutdown(context.Background())
	if old.Driver() != queue.DriverAsynq || next.Driver() != queue.DriverRedis {
		t.Fatal("incorrect transport identity")
	}
	deliveries := make(chan struct{}, 5)
	register := func(q *queue.Queue, owner string) {
		q.Register("cutover", func(ctx context.Context, m queue.Message) error {
			if string(m.PayloadBytes()) != owner {
				t.Errorf("cross-delivery to %s", owner)
			}
			select {
			case deliveries <- struct{}{}:
			default:
				t.Error("unexpected duplicate")
			}
			return nil
		})
	}
	register(old, "old")
	register(next, "next")
	send := func(q *queue.Queue, owner string, delay time.Duration) {
		if _, err := q.Dispatch(t.Context(), queue.NewJob("cutover").OnQueue(name).Payload([]byte(owner)).Delay(delay)); err != nil {
			t.Fatal(err)
		}
	}
	send(old, "old", 2*time.Second)
	send(next, "next", 0)
	for _, q := range []*queue.Queue{old, next} {
		if err := q.StartWorkers(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	send(next, "next", 2*time.Second)
	send(old, "old", 0)
	for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); {
		if len(deliveries) > 4 {
			t.Fatal("duplicate delivery")
		}
		if len(deliveries) == 4 {
			drained := true
			for _, q := range []*queue.Queue{old, next} {
				stats, err := q.Stats(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				c := stats.ByQueue[name]
				drained = drained && c.Processed == 2 && c.Pending+c.Active+c.Retry+c.Archived+c.Scheduled == 0
			}
			if drained {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("failed to drain both transports after %d deliveries", len(deliveries))
}
