module goforj.dev/queue/driver/postgresqueue

go 1.27.0

require (
	github.com/jackc/pgx/v5 v5.14.0
	goforj.dev/queue v0.8.0
	goforj.dev/queue/driver/sqlqueuecore v0.8.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.4 // indirect
	github.com/stretchr/testify v1.12.1 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

replace goforj.dev/queue => ../..

replace goforj.dev/queue/driver/sqlqueuecore => ../sqlqueuecore
