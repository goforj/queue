//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"context"
	"fmt"
	"github.com/goforj/queue"
)

func main() {
	// NewFake creates the canonical fake for direct and workflow tests.

	// Example: fake queue assertions
	fake := queue.NewFake()
	_ = fake.Dispatch(context.Background(),
		queue.NewJob("emails:send").
			Payload(map[string]any{"id": 1}).
			OnQueue("critical"),
	)
	records := fake.Records()
	fmt.Println(len(records), records[0].Queue, records[0].Job.Type)
	// 1 critical emails:send
}
