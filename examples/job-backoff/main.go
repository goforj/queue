//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"goforj.dev/queue"
	"time"
)

func main() {
	// Backoff sets delay between retries.

	// Example: backoff
	job := queue.NewJob("emails:send").Backoff(500 * time.Millisecond)
	_ = job
}
