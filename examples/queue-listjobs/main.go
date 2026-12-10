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
	// ListJobs lists jobs via queue admin capability when supported.

	// Example: queue method list jobs
	q, err := redisqueue.New("127.0.0.1:6379")
	if err != nil {
		return
	}
	_, err = q.ListJobs(context.Background(), queue.ListJobsOptions{
		Queue: "default",
		State: queue.JobStatePending,
	})
	_ = err
}
