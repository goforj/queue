module goforj.dev/queue/driver/mysqlqueue

go 1.27.0

require (
	github.com/go-sql-driver/mysql v1.11.0
	goforj.dev/queue v0.8.0
	goforj.dev/queue/driver/sqlqueuecore v0.8.0
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/klauspost/compress v1.20.2 // indirect
)

replace goforj.dev/queue => ../..

replace goforj.dev/queue/driver/sqlqueuecore => ../sqlqueuecore
