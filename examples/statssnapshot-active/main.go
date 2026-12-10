//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"fmt"
	"goforj.dev/queue"
)

func main() {
	// Active returns active count for a queue.

	// Example: active count getter
	snapshot := queue.StatsSnapshot{
		ByQueue: map[string]queue.QueueCounters{
			"default": {Active: 2},
		},
	}
	fmt.Println(snapshot.Active("default"))
	// 2
}
