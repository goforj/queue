//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"context"
	"goforj.dev/queue"
	"goforj.dev/queue/driver/redisqueue"
)

func main() {
	// DeleteJob deletes a job via queue admin capability when supported.

	// Example: queue method delete job
	q, err := redisqueue.New("127.0.0.1:6379")
	if err != nil {
		return
	}
	if !queue.SupportsQueueAdmin(q) {
		return
	}
	err = q.DeleteJob(context.Background(), "default", "job-id")
	_ = err
}
