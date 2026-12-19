//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"context"
	"goforj.dev/queue"
)

func main() {
	// Register is a compatibility no-op because explicit execution uses Registrar.

	// Example: register no-op on fake
	fake := queue.NewFake()
	fake.Register("emails:send", func(context.Context, queue.Job) error { return nil })
}
