package examples_test

// Generated example mains use the ignore build tag and compile through overlays.
// Keep their module graph visible to tidy and dependency update tools.
import (
	_ "goforj.dev/queue"
	_ "goforj.dev/queue/driver/mysqlqueue"
	_ "goforj.dev/queue/driver/natsqueue"
	_ "goforj.dev/queue/driver/postgresqueue"
	_ "goforj.dev/queue/driver/rabbitmqqueue"
	_ "goforj.dev/queue/driver/redisqueue"
	_ "goforj.dev/queue/driver/sqlitequeue"
	_ "goforj.dev/queue/driver/sqlqueuecore"
	_ "goforj.dev/queue/driver/sqsqueue"
	_ "goforj.dev/queue/driver/temporalqueue"
)
