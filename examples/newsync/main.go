//go:build ignore
// +build ignore

// examplegen:generated

package main

import "goforj.dev/queue"

func main() {
	// NewSync creates a Queue on the synchronous in-process backend.

	// Example: sync backend
	q, err := queue.NewSync()
	if err != nil {
		return
	}
	_ = q
}
