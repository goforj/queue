//go:build rediscompare

// Package rediscompare exercises real Redis servers with identical Queue workloads.
package rediscompare

import (
	"fmt"
	"os"
	"reflect"

	"goforj.dev/queue"
	"goforj.dev/queue/driver/redisqueue"
	"goforj.dev/queue/queueconfig"
)

const workers = 8

// connect requires an explicit driver to prevent accidentally measuring the same transport twice.
func connect(addr, name string) (*queue.Queue, error) {
	base := queueconfig.DriverBaseConfig{DefaultQueue: name}
	driver := "redis"
	if _, native := reflect.TypeFor[redisqueue.Config]().FieldByName("Lease"); !native {
		driver = "asynq"
	}
	if os.Getenv("INTEGRATION_REDIS_DRIVER") != driver {
		return nil, fmt.Errorf("compiled %s driver, run scripts/compare-redis.sh to select the benchmark", driver)
	}
	return redisqueue.NewWithConfig(redisqueue.Config{DriverBaseConfig: base, Addr: addr}, queue.WithWorkers(workers))
}
