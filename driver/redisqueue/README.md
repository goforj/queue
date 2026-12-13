# Redigo queue driver

Use this optional driver to run GoForj Queue workers against standalone Redis. The existing `asynqqueue` driver continues to use Asynq. The native driver reports `redis` and the Asynq driver reports `asynq`. Each reads its own keys. **Upgrading the same import path does not move existing jobs.**

## Connect

Import `goforj.dev/queue/driver/redisqueue`. For a local Redis server, call `redisqueue.New("127.0.0.1:6379", queue.WithWorkers(8))`. For a named subscription, configure the producer and consumer with the same default queue.

```go
q, err := redisqueue.NewWithConfig(redisqueue.Config{
    DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: "invoices"},
    Addr:             "127.0.0.1:6379",
}, queue.WithWorkers(8))
if err != nil {
    return err
}
defer q.Shutdown(context.Background())

q.Register("invoice.send", sendInvoice)
if err := q.StartWorkers(ctx); err != nil {
    return err
}
_, err = q.Dispatch(ctx,
    queue.NewJob("invoice.send").OnQueue("invoices").Payload(invoice).Retry(3),
)
if err != nil {
    return err
}
<-ctx.Done()
return nil
```

Pass a shutdown context with a deadline when the application has a fixed termination budget. Stop producers before draining workers. Shutdown stops intake and waits for active handlers. Timeouts and cancellation require handlers to respect their contexts.

Set `Queues` to a map of queue names and positive weights to subscribe to several queues. For example, `map[string]int{"invoices": 3, "reports": 1}` gives invoices three out of every four first choices. Include the default queue explicitly when using this option. Producers may target queues outside their subscriptions. Workers check for remote work every 750 ms with the default lease. Dispatch on the same queue handle can wake workers immediately.

## Delivery and recovery

- Treat delivery as at least once. Keep a durable business idempotency key at the point that applies the effect. If Redis loses the reply to a dispatch, the job might already exist. Retrying blindly can enqueue it twice.
- The default lease is one minute. A crashed worker's job becomes eligible again when that lease expires. Recovery retains the dispatch ID and application retry budget. A late response from an old worker cannot settle another worker's lease.
- The driver retries interrupted acknowledgements and renewals with the original lease token for up to half a lease, capped at 30 seconds. Heartbeats use Redis time. A stalled process can still finish an external action after another worker takes ownership.
- The default handler timeout is 30 seconds. Retry delays use a quartic schedule with jitter. Fixed per-job backoff is unsupported. Uniqueness requires at least one second. Clearing jobs preserves outstanding uniqueness claims, pause state and history.
- Each queue keeps the latest 1,000 archived jobs by default. Configure `ArchiveLimit` to adjust retention. Archive contents can include sensitive payloads and error messages. Restrict Redis access accordingly.

## Deployment

Use a dedicated standalone Redis database with noeviction, persistence and enough free memory for the maximum backlog and archives. Run the application with a Redis account allowed to execute the driver's Lua scripts and their commands. Configure `Username`, `Password`, `DB` and `TLS` as appropriate. Keep queue names bounded because the driver retains a registry and up to seven days of minute history per queue.

The key prefix is `forj:queue:v1:`. Use Queue's administration APIs for these jobs. Asynq tooling cannot inspect them. This driver does not implement Sentinel discovery, Redis Cluster routing or automatic replica promotion. A promoted replica can lose writes it never received. The failover test waits for a replication barrier before stopping the primary and reconnects to the new endpoint.

## Switch and roll back

1. Start new workers with the same handler versions and queue subscriptions. Keep the old workers running. Check readiness and send a test job with a known business key.
2. Route a small, distinct set of producers to Redigo. Send each job through one driver only. The two drivers do not share uniqueness claims.
3. Compare enqueue latency, age of the oldest pending job, backlog, retries, failed jobs, Redis memory and duplicate business effects. Compare metrics by driver.
4. To roll back, route new dispatches to Asynq. Leave Redigo consumers running for jobs already accepted. Verify both delayed and retry queues as well as pending and active work.
5. Retire a consumer only when its queues have drained and archived jobs have been reviewed or retained for later replay. Preserve the original driver for replay. Do not copy or rename Redis keys.

## Check a deployment candidate

From the repository root, point `REDIS_TEST_ADDR` at a disposable standalone Redis server. The tests write data and disconnect test clients. The optional fault suite creates isolated containers and requires a local `redis:7.4` image.

```sh
(cd driver/redisqueue && go test -race -count=3 ./...)
cd integration
for driver in redis asynq; do
  INTEGRATION_REDIS_DRIVER=$driver REDIS_TEST_ADDR=$REDIS_TEST_ADDR \
    REDIS_TEST_FAULTS=1 REDIS_TEST_JOBS=30000 \
    go test -tags=rediscompare -count=1 -timeout=10m -v ./rediscompare
done
```

Set `REDIS_TEST_JOBS=1000000` and run only `TestLoad` with a 25-minute timeout for a longer check. The test verifies payloads, dispatch IDs, duplicates and final queue state. Use `REDIS_TEST_BYTES`, `REDIS_TEST_WINDOW` and `REDIS_TEST_PRODUCERS` to match the expected workload. The eight workers check payloads without application I/O. Use representative handlers for capacity planning.
