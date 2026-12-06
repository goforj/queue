module github.com/goforj/queue

go 1.27.0

replace github.com/goforj/queue/driver/natsqueue => ./driver/natsqueue

replace github.com/goforj/queue/driver/sqlqueuecore => ./driver/sqlqueuecore

replace github.com/goforj/queue/driver/mysqlqueue => ./driver/mysqlqueue

replace github.com/goforj/queue/driver/postgresqueue => ./driver/postgresqueue

replace github.com/goforj/queue/driver/sqlitequeue => ./driver/sqlitequeue

replace github.com/goforj/queue/driver/rabbitmqqueue => ./driver/rabbitmqqueue

replace github.com/goforj/queue/driver/redisqueue => ./driver/redisqueue

replace github.com/goforj/queue/driver/sqsqueue => ./driver/sqsqueue
