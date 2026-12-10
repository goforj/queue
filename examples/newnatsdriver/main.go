//go:build ignore
// +build ignore

// examplegen:manual

package main

import "goforj.dev/queue/driver/natsqueue"

func main() {
	q, err := natsqueue.New("nats://127.0.0.1:4222")
	if err != nil {
		return
	}
	_ = q
}

