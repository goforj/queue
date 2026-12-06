# Temporal driver for Queue jobs

Import the optional `github.com/goforj/queue/driver/temporalqueue` module. The root Queue module does not depend on the Temporal SDK. The Temporal driver uses SDK 1.45.0 and follows the repository's Go 1.27 minimum.

The Temporal driver transports ordinary Queue jobs through Temporal-managed executions. Queue owns job registration, dispatch, retry options, and handler execution. Each accepted Queue job has an internal Temporal workflow execution and activity history. Those workflow names and inputs belong to the driver's transport protocol.

## Construct a worker

Register Queue handlers before starting workers. The driver starts the SDK workers when Queue starts its worker runtime.

```go
package main

import (
	"context"
	"log"
	"time"

	"github.com/goforj/queue"
	"github.com/goforj/queue/driver/temporalqueue"
	"github.com/goforj/queue/queueconfig"
	"go.temporal.io/sdk/client"
)

func main() {
	q, err := temporalqueue.NewWithConfig(temporalqueue.Config{
		DriverBaseConfig:       queueconfig.DriverBaseConfig{DefaultQueue: "reports"},
		ClientOptions:          client.Options{HostPort: "localhost:7233"},
		DefaultActivityTimeout: 30 * time.Second,
		ShutdownTimeout:        15 * time.Second,
	}, queue.WithWorkers(4))
	if err != nil {
		log.Fatal(err)
	}
	q.Register("reports:notify", func(_ context.Context, message queue.Message) error {
		var report struct {
			ID string `json:"id"`
		}
		if err := message.Bind(&report); err != nil {
			return err
		}
		log.Printf("Notified report %s", report.ID)
		return nil
	})
	if err := q.Run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
```

Dispatchers use the same Queue API as other drivers. Put the dispatch in an application function that already has its queue and context:

```go
func dispatchReport(ctx context.Context, q *queue.Queue) error {
	_, err := q.Dispatch(ctx, queue.NewJob("reports:notify").Payload(map[string]string{"id": "R-42"}))
	return err
}
```

## Configure worker roles

By default, one Temporal task queue carries both workflow tasks and activity tasks for Queue's internal job execution. Set `WorkflowTaskQueue` and `ActivityTaskQueue` together to poll those roles separately. Use `WorkflowWorkerOptions` and `ActivityWorkerOptions` for their SDK worker settings. `queue.WithWorkers` sets the activity execution capacity in the combined topology.

`DefaultActivityTimeout` is required and must be at least one second. A positive `Job.Timeout` overrides it. `ShutdownTimeout` is required and bounds worker shutdown. `ClientOptions` configures an owned SDK client. Use `Binding` when several Queue resources share an explicitly managed client. Close Queue resources before closing a borrowed binding.

Run application workflows on workers you create and configure through the Temporal SDK or your workflow library. Give those workers their own task queues. `Client(q)` returns the Queue resource's borrowed SDK client, and `WorkerRouting(q)` reports the task queues Queue polls for job delivery.

Temporal owns job timing and the direct delivery protocol. The driver rejects Queue clock overrides. Temporal namespace retention and access policy remain the operator's responsibility because accepted Queue jobs use service history while they execute.

## Job delivery behavior

Each job starts one internal Temporal execution. Queue handler code runs in an activity. `Job.Retry(n)` allows `n+1` total attempts. A job's retry, timeout, delay, and backoff settings are translated to the Temporal activity policy within the driver's supported duration limits. A Queue permanent error and a handler panic become terminal job failures. Retryable handler errors follow the configured attempt policy.

The driver rejects Queue features that do not have an ordinary job transport contract, including unique delivery and queue administration. Use a Queue backend that supports the required feature.

## Upgrade from Queue v0.4.1

Follow the [v0.4.1 orchestration cutover](direct-delivery-migration.md#queue-v041-orchestration-cutover) if you used chains, batches, continuations, or application workflow registrations. Move registrations from `Config.Register` to an application-owned SDK worker for new workflow executions. Keep compatible workers on the legacy task queues until their existing executions finish.

## Local service

Start the pinned development service used by the integration suite:

```sh
docker run --rm --name queue-temporal-dev -p 127.0.0.1:7233:7233 \
	temporalio/temporal@sha256:2c344b4a39b4489fc6944db095f628f0c30659836faf11780a4dc435599e80e3 \
	server start-dev --ip 0.0.0.0 --headless
```

The development service has ephemeral history and no namespace authentication. Production workers need the configured endpoint, TLS trust, namespace permissions, and a retention period that covers accepted job executions.
