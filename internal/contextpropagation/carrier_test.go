package contextpropagation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

type testPropagator struct {
	fields map[string]string
	value  context.Context
}

// Inject supplies the configured carrier.
func (p testPropagator) Inject(context.Context) map[string]string { return p.fields }

// Extract supplies the configured extracted context.
func (p testPropagator) Extract(context.Context, map[string]string) context.Context {
	return p.value
}

// TestCaptureBounds verifies that large carriers are dropped before delivery.
func TestCaptureBounds(t *testing.T) {
	many := make(map[string]string)
	for i := range maxEntries + 1 {
		many[fmt.Sprint(i)] = "v"
	}
	for _, tc := range []struct {
		name   string
		fields map[string]string
	}{
		{name: "empty"},
		{name: "too many fields", fields: many},
		{name: "large value", fields: map[string]string{"key": strings.Repeat("a", maxBytes)}},
		{name: "large encoded value", fields: map[string]string{"key": strings.Repeat("\n", maxBytes/2)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Capture(t.Context(), testPropagator{fields: tc.fields}); got != nil {
				t.Fatalf("unexpected carrier of %d bytes", len(got))
			}
		})
	}
	if got := Capture(t.Context(), nil); got != nil {
		t.Fatalf("unexpected carrier %q", got)
	}
	if got := string(Capture(nil, testPropagator{fields: map[string]string{"traceparent": "id"}})); got != `{"traceparent":"id"}` {
		t.Fatalf("carrier = %q", got)
	}
}

// TestRestorePreservesWorkerLifetime validates both the carrier and the receiving context.
func TestRestorePreservesWorkerLifetime(t *testing.T) {
	type traceKey struct{}
	type workerKey struct{}
	worker, cancel := context.WithTimeout(context.WithValue(t.Context(), workerKey{}, "worker"), time.Minute)
	defer cancel()
	extracted := context.WithValue(context.Background(), traceKey{}, "trace")
	propagator := testPropagator{value: extracted}
	many := make(map[string]string)
	for i := range maxEntries + 1 {
		many[fmt.Sprint(i)] = "v"
	}
	excessFields, err := json.Marshal(many)
	if err != nil {
		t.Fatal(err)
	}
	for _, carrier := range []json.RawMessage{nil, []byte(`{}`), []byte(`{`), []byte(strings.Repeat(" ", maxBytes+1)), excessFields} {
		if got := Restore(worker, propagator, carrier); got != worker {
			t.Fatalf("invalid carrier changed the worker context")
		}
	}
	valid := json.RawMessage(`{"traceparent":"id"}`)
	if got := Restore(worker, nil, valid); got != worker {
		t.Fatal("disabled extraction changed the worker context")
	}
	if got := Restore(worker, testPropagator{}, valid); got != worker {
		t.Fatal("nil extraction changed the worker context")
	}
	restored := Restore(worker, propagator, valid)
	deadline, _ := worker.Deadline()
	if got, ok := restored.Deadline(); !ok || !got.Equal(deadline) {
		t.Fatalf("restored deadline = %v, want %v", got, deadline)
	}
	if restored.Value(traceKey{}) != "trace" || restored.Value(workerKey{}) != "worker" {
		t.Fatal("restored context lost trace or worker values")
	}
	cancel()
	if restored.Err() != context.Canceled {
		t.Fatalf("restored context error = %v", restored.Err())
	}
	if got := Restore(nil, propagator, valid); got.Value(traceKey{}) != "trace" {
		t.Fatalf("restored trace from nil receiver = %v", got.Value(traceKey{}))
	}
}
