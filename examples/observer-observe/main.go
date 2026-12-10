//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"context"
	"goforj.dev/queue"
)

func main() {
	// Observe handles a queue runtime event.

	// Example: observe runtime event
	var observer queue.Observer
	observer.Observe(context.Background(), queue.Event{
		Kind:   queue.EventEnqueueAccepted,
		Driver: queue.DriverSync,
		Queue:  "default",
	})
}
