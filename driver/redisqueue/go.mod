module goforj.dev/queue/driver/redisqueue

go 1.27.0

require (
	github.com/gomodule/redigo v1.9.3
	goforj.dev/queue v0.8.0
)

require github.com/stretchr/testify v1.12.1 // indirect

replace goforj.dev/queue => ../..
