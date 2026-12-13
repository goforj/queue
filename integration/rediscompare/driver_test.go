//go:build rediscompare

// Package rediscompare exercises real Redis servers with identical Queue workloads.
package rediscompare

import (
	"fmt"
	"os"

	"goforj.dev/queue"
	"goforj.dev/queue/driver/asynqqueue"
	"goforj.dev/queue/driver/redisqueue"
	"goforj.dev/queue/queueconfig"
)

const workers = 8

// connect requires an explicit driver to prevent accidentally measuring the same transport twice.
func connect(addr, name string) (*queue.Queue, error) {
	base := queueconfig.DriverBaseConfig{DefaultQueue: name}
	switch os.Getenv("INTEGRATION_REDIS_DRIVER") {
	case "asynq":
		return asynqqueue.NewWithConfig(asynqqueue.Config{DriverBaseConfig: base, Addr: addr, ServerLogLevel: asynqqueue.ServerLogLevelError}, queue.WithWorkers(workers))
	case "redis":
		return redisqueue.NewWithConfig(redisqueue.Config{DriverBaseConfig: base, Addr: addr}, queue.WithWorkers(workers))
	default:
		return nil, fmt.Errorf("set INTEGRATION_REDIS_DRIVER to redis or asynq")
	}
}
