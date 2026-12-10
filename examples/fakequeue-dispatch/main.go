//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"context"
	"goforj.dev/queue"
)

func main() {
	// Dispatch records a typed job payload in-memory using the fake default queue.

	// Example: dispatch to fake queue
	fake := queue.NewFake()
	err := fake.Dispatch(context.Background(), queue.NewJob("emails:send").OnQueue("default"))
	_ = err
}
