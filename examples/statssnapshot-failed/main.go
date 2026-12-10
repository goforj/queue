//go:build ignore
// +build ignore

// examplegen:generated

package main

import (
	"fmt"
	"goforj.dev/queue"
)

func main() {
	// Failed returns failed count for a queue.

	// Example: failed count getter
	snapshot := queue.StatsSnapshot{
		ByQueue: map[string]queue.QueueCounters{
			"default": {Failed: 2},
		},
	}
	fmt.Println(snapshot.Failed("default"))
	// 2
}
