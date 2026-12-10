//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"fmt"
	"goforj.dev/queue"
)

func main() {
	// Scheduled returns scheduled count for a queue.

	// Example: scheduled count getter
	snapshot := queue.StatsSnapshot{
		ByQueue: map[string]queue.QueueCounters{
			"default": {Scheduled: 4},
		},
	}
	fmt.Println(snapshot.Scheduled("default"))
	// 4
}
