//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"context"
	"fmt"
	"goforj.dev/queue"
)

func main() {
	// Reset clears recorded dispatches and pending failures while keeping registered handlers.

	// Example: reset records
	fake := queue.NewFake()
	_ = fake.Dispatch(context.Background(), queue.NewJob("emails:send").OnQueue("default"))
	fmt.Println(len(fake.Records()))
	fake.Reset()
	fmt.Println(len(fake.Records()))
	// 1
	// 0
}
