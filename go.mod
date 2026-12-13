module goforj.dev/queue

go 1.27.0

replace goforj.dev/queue/driver/natsqueue => ./driver/natsqueue

replace goforj.dev/queue/driver/sqlqueuecore => ./driver/sqlqueuecore

replace goforj.dev/queue/driver/mysqlqueue => ./driver/mysqlqueue

replace goforj.dev/queue/driver/postgresqueue => ./driver/postgresqueue

replace goforj.dev/queue/driver/sqlitequeue => ./driver/sqlitequeue

replace goforj.dev/queue/driver/rabbitmqqueue => ./driver/rabbitmqqueue

replace goforj.dev/queue/driver/asynqqueue => ./driver/asynqqueue

replace goforj.dev/queue/driver/redisqueue => ./driver/redisqueue

replace goforj.dev/queue/driver/sqsqueue => ./driver/sqsqueue
