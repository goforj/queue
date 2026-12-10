//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"goforj.dev/queue"
	"time"
)

func main() {
	// Delay defers execution by duration.

	// Example: delay
	job := queue.NewJob("emails:send").Delay(300 * time.Millisecond)
	_ = job
}
