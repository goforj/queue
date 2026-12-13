# Redigo queue driver

Use `redisqueue` for standalone Redis. It uses Redigo and reports `queue.DriverRedis`. If you already run Asynq-backed workers, [drain their queues before upgrading](#switch-and-roll-back).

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

The previous `redisqueue` release used Asynq. The native driver uses different keys and does not import those jobs. Remove `ServerLogLevel` and `ShutdownTimeout` from your driver configuration. Use the application logger and pass a deadline to `Shutdown`.

1. Keep your previous binaries and stop producers, including scheduled dispatches.
2. Leave the previous workers running until pending, active, delayed and retry jobs have drained. Review archived jobs and keep the previous binary if you need to replay them.
3. Start the new workers with the same subscriptions. Verify a test job before restarting producers. The two formats have independent uniqueness claims.
4. To roll back, stop producers again. Drain native jobs with native workers before restarting the previous binaries. Do not copy or rename keys.

## Check a deployment candidate

From the repository root, point `REDIS_TEST_ADDR` at a disposable standalone Redis server. The tests write data and disconnect test clients. The optional fault suite creates isolated containers and requires a local `redis:7.4` image.

```sh
(cd driver/redisqueue && go test -race -count=3 ./...)
REDIS_TEST_FAULTS=1 REDIS_TEST_JOBS=30000 scripts/compare-redis.sh
```

The script runs the same tests against the checkout and the Asynq-backed `redisqueue` v0.6.0 release. It selects the historical driver in a temporary module file.

Set `REDIS_TEST_JOBS=1000000` and run only `TestLoad` with a 25-minute timeout for a longer check. The test verifies payloads, dispatch IDs, duplicates and final queue state. Use `REDIS_TEST_BYTES`, `REDIS_TEST_WINDOW` and `REDIS_TEST_PRODUCERS` to match the expected workload. The eight workers check payloads without application I/O. Use representative handlers for capacity planning.
