//go:build integration

package all_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	. "github.com/goforj/queue"
	"github.com/goforj/queue/integration/testenv"
)

func TestIntegrationQueue_AllBackends(t *testing.T) {
	fx := []struct {
		name     string
		executes bool
		newQ     func(t *testing.T) (*Queue, string)
	}{
		{
			name:     testenv.BackendNull,
			executes: false,
			newQ: func(t *testing.T) (*Queue, string) {
				q, err := newQueue(nullCfg())
				if err != nil {
					t.Fatalf("new null queue failed: %v", err)
				}
				return q, uniqueQueueName("queue-null")
			},
		},
		{
			name:     testenv.BackendSync,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				q, err := newQueue(syncCfg())
				if err != nil {
					t.Fatalf("new sync queue failed: %v", err)
				}
				return q, uniqueQueueName("queue-sync")
			},
		},
		{
			name:     testenv.BackendWorkerpool,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				q, err := newQueue(workerpoolCfg())
				if err != nil {
					t.Fatalf("new workerpool queue failed: %v", err)
				}
				return q, uniqueQueueName("queue-workerpool")
			},
		},
		{
			name:     testenv.BackendRedis,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				q, err := newQueue(withDefaultQueue(redisCfg(integrationRedis.addr), "default"))
				if err != nil {
					t.Fatalf("new redis queue failed: %v", err)
				}
				return q, "default"
			},
		},
		{
			name:     testenv.BackendMySQL,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				queueName := uniqueQueueName("queue-mysql")
				q, err := newQueue(withDefaultQueue(mysqlCfg(mysqlDSN(integrationMySQL.addr)), queueName))
				if err != nil {
					t.Fatalf("new mysql queue failed: %v", err)
				}
				return q, queueName
			},
		},
		{
			name:     testenv.BackendPostgres,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				queueName := uniqueQueueName("queue-postgres")
				q, err := newQueue(withDefaultQueue(postgresCfg(postgresDSN(integrationPostgres.addr)), queueName))
				if err != nil {
					t.Fatalf("new postgres queue failed: %v", err)
				}
				return q, queueName
			},
		},
		{
			name:     testenv.BackendSQLite,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				queueName := uniqueQueueName("queue-sqlite")
				q, err := newQueue(withDefaultQueue(sqliteCfg(fmt.Sprintf("%s/queue-integration-%d.db", t.TempDir(), time.Now().UnixNano())), queueName))
				if err != nil {
					t.Fatalf("new sqlite queue failed: %v", err)
				}
				return q, queueName
			},
		},
		{
			name:     testenv.BackendNATS,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				queueName := uniqueQueueName("queue-nats")
				q, err := newQueue(withDefaultQueue(natsCfg(integrationNATS.url), queueName))
				if err != nil {
					t.Fatalf("new nats queue failed: %v", err)
				}
				return q, queueName
			},
		},
		{
			name:     testenv.BackendSQS,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				physical := uniqueQueueName("queue-sqs")
				q, err := newQueue(withDefaultQueue(sqsCfg(integrationSQS.region, integrationSQS.endpoint, integrationSQS.accessKey, integrationSQS.secretKey), physical))
				if err != nil {
					t.Fatalf("new sqs queue failed: %v", err)
				}
				return q, physical
			},
		},
		{
			name:     testenv.BackendRabbitMQ,
			executes: true,
			newQ: func(t *testing.T) (*Queue, string) {
				physical := uniqueQueueName("queue-rabbitmq")
				q, err := newQueue(withDefaultQueue(rabbitmqCfg(integrationRabbitMQ.url), physical))
				if err != nil {
					t.Fatalf("new rabbitmq queue failed: %v", err)
				}
				return q, physical
			},
		},
	}

	for _, backend := range fx {
		backend := backend
		t.Run(backend.name, func(t *testing.T) {
			if !integrationBackendEnabled(backend.name) {
				t.Skipf("%s integration backend not selected", backend.name)
			}
			t.Parallel()

			q, queueName := backend.newQ(t)
			q = q.WithWorkers(4)
			if err := q.StartWorkers(context.Background()); err != nil {
				t.Fatalf("start workers failed: %v", err)
			}
			defer func() {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = q.Shutdown(shutdownCtx)
			}()

			testQueueJobUniqueScenario(t, q, queueName)

			if !backend.executes {
				testQueueJobNullScenario(t, q, queueName)
				return
			}

			testQueueJobDispatchScenario(t, q, queueName)

		})
	}
}

// testQueueJobUniqueScenario exercises logical identity through the normal public facade.
func testQueueJobUniqueScenario(t *testing.T, q *Queue, queueName string) {
	t.Helper()

	type payload struct {
		AccountID string `json:"account_id"`
	}

	jobType := uniqueQueueJobType("queue:unique")
	q.Register(jobType, func(context.Context, Message) error { return nil })
	newUniqueJob := func() Job {
		return NewJob(jobType).
			Payload(payload{AccountID: "account-123"}).
			OnQueue(queueName).
			UniqueFor(time.Minute)
	}

	if _, err := q.Dispatch(context.Background(), newUniqueJob()); err != nil {
		t.Fatalf("unique scenario: initial dispatch failed: %v", err)
	}
	if _, err := q.Dispatch(context.Background(), newUniqueJob()); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("unique scenario: duplicate dispatch error = %v, want %v", err, ErrDuplicate)
	}
}

func testQueueJobNullScenario(t *testing.T, q *Queue, queueName string) {
	t.Helper()

	seen := make(chan struct{}, 1)
	q.Register("queue:null:dispatch", func(context.Context, Message) error { seen <- struct{}{}; return nil })
	if _, err := q.Dispatch(context.Background(), NewJob("queue:null:dispatch").OnQueue(queueName)); err != nil {
		t.Fatalf("null scenario: dispatch failed: %v", err)
	}
	select {
	case <-seen:
		t.Fatal("null scenario: handler executed")
	case <-time.After(100 * time.Millisecond):
	}
}

func testQueueJobDispatchScenario(t *testing.T, q *Queue, queueName string) {
	t.Helper()

	type payload struct {
		URL string `json:"url"`
	}
	seen := make(chan Message, 1)
	jobType := uniqueQueueJobType("queue:dispatch")

	q.Register(jobType, func(_ context.Context, j Message) error {
		var p payload
		if err := j.Bind(&p); err != nil {
			return err
		}
		select {
		case seen <- j:
		default:
		}
		return nil
	})

	result, err := q.Dispatch(context.Background(), NewJob(jobType).Payload(payload{
		URL: "https://goforj.dev/health",
	}).OnQueue(queueName))
	if err != nil {
		t.Fatalf("dispatch scenario: dispatch failed: %v", err)
	}

	select {
	case message := <-seen:
		var got payload
		if err := message.Bind(&got); err != nil {
			t.Fatalf("dispatch scenario: bind delivered payload: %v", err)
		}
		if got.URL != "https://goforj.dev/health" {
			t.Fatalf("dispatch scenario: unexpected url %q", got.URL)
		}
		if message.SchemaVersion == 0 || message.DispatchID != result.DispatchID || message.JobID == "" {
			t.Fatalf("dispatch scenario: incomplete correlation message=%+v result=%+v", message, result)
		}
		if message.JobType != jobType {
			t.Fatalf("dispatch scenario: incorrect direct identity %+v", message)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("dispatch scenario: timed out waiting for handler")
	}
}

func uniqueQueueJobType(prefix string) string {
	return fmt.Sprintf("%s:%d", prefix, time.Now().UnixNano())
}

// waitForQueueJob waits for observable worker effects.
func waitForQueueJob(t *testing.T, timeout time.Duration, label string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if ready() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", label)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
