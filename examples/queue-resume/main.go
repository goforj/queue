//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"context"
	"goforj.dev/queue"
)

func main() {
	// Resume resumes consumption for a queue when supported by the underlying driver.

	// Example: resume queue
	q, err := queue.NewSync()
	if err != nil {
		return
	}
	if queue.SupportsPause(q) {
		_ = q.Resume(context.Background(), "default")
	}
}
