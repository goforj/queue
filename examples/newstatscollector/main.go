//go:build ignore
// +build ignore

// examplegen:generated

package main

import "goforj.dev/queue"

func main() {
	// NewStatsCollector creates an event collector for queue counters.

	// Example: new stats collector
	collector := queue.NewStatsCollector()
	_ = collector
}
