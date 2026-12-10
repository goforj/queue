//go:build ignore
// +build ignore

// examplegen:generated

package main

import "goforj.dev/queue"

func main() {
	// Retry sets max retry attempts.

	// Example: retry
	job := queue.NewJob("emails:send").Retry(4)
	_ = job
}
