//go:build ignore
// +build ignore

// examplegen:generated

package main

import "goforj.dev/queue"

func main() {
	// OnQueue sets the target queue name.

	// Example: on queue
	job := queue.NewJob("emails:send").OnQueue("critical")
	_ = job
}
