module goforj.dev/queue/driver/mysqlqueue

go 1.27.0

require (
	github.com/go-sql-driver/mysql v1.10.2
	goforj.dev/queue v0.6.0
	goforj.dev/queue/driver/sqlqueuecore v0.6.0
)

require filippo.io/edwards25519 v1.2.0 // indirect

replace goforj.dev/queue => ../..

replace goforj.dev/queue/driver/sqlqueuecore => ../sqlqueuecore
