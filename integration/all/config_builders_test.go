//go:build integration

package all_test

import (
	"goforj.dev/queue"
	"goforj.dev/queue/driver/asynqqueue"
	"goforj.dev/queue/driver/mysqlqueue"
	"goforj.dev/queue/driver/natsqueue"
	"goforj.dev/queue/driver/postgresqueue"
	"goforj.dev/queue/driver/rabbitmqqueue"
	"goforj.dev/queue/driver/redisqueue"
	"goforj.dev/queue/driver/sqlitequeue"
	"goforj.dev/queue/driver/sqsqueue"
	"goforj.dev/queue/integration/testenv"
	"goforj.dev/queue/queueconfig"
)

func nullCfg() queue.Config       { return queue.Config{Driver: queue.DriverNull} }
func syncCfg() queue.Config       { return queue.Config{Driver: queue.DriverSync} }
func workerpoolCfg() queue.Config { return queue.Config{Driver: queue.DriverWorkerpool} }

func redisCfg(addr string) redisqueue.Config {
	return redisqueue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{}, Addr: addr}
}
func natsCfg(url string) natsqueue.Config {
	return natsqueue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{}, URL: url}
}
func rabbitmqCfg(url string) rabbitmqqueue.Config {
	return rabbitmqqueue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{}, URL: url}
}
func mysqlCfg(dsn string) mysqlqueue.Config {
	return mysqlqueue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{}, DSN: dsn}
}
func postgresCfg(dsn string) postgresqueue.Config {
	return postgresqueue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{}, DSN: dsn}
}
func sqliteCfg(dsn string) sqlitequeue.Config {
	return sqlitequeue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{}, DSN: dsn}
}
func sqsCfg(region, endpoint, accessKey, secretKey string) sqsqueue.Config {
	return sqsqueue.Config{
		DriverBaseConfig: queueconfig.DriverBaseConfig{},
		Region:           region,
		Endpoint:         endpoint,
		AccessKey:        accessKey,
		SecretKey:        secretKey,
	}
}

func withDefaultQueue[T any](cfg T, name string) T {
	switch c := any(&cfg).(type) {
	case *queue.Config:
		c.DefaultQueue = name
	case *redisqueue.Config:
		c.DefaultQueue = name
	case *asynqqueue.Config:
		c.DefaultQueue = name
	case *natsqueue.Config:
		c.DefaultQueue = name
	case *sqsqueue.Config:
		c.DefaultQueue = name
	case *rabbitmqqueue.Config:
		c.DefaultQueue = name
	case *mysqlqueue.Config:
		c.DefaultQueue = name
	case *postgresqueue.Config:
		c.DefaultQueue = name
	case *sqlitequeue.Config:
		c.DefaultQueue = name
	}
	return cfg
}

func mysqlDSN(addr string) string    { return testenv.MySQLDSN(addr) }
func postgresDSN(addr string) string { return testenv.PostgresDSN(addr) }

// asynqCfg selects the original transport for assertions against Asynq's inspector.
func asynqCfg(addr string) asynqqueue.Config { return asynqqueue.Config{Addr: addr} }
