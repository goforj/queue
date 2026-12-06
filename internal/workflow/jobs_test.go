package workflow

import (
	"context"
	"errors"
	"testing"
)

// TestCoordinatorSharesHandlerReplacement proves workflow nodes and ordinary
// jobs resolve one live registry rather than copies captured by construction.
func TestCoordinatorSharesHandlerReplacement(t *testing.T) {
	transport := newDirectTestRuntime()
	jobs, err := NewJobs(transport, JobConfig{})
	if err != nil {
		t.Fatal(err)
	}
	coordinator := NewCoordinator(jobs)
	jobs.Register("shared:job", func(context.Context, Context) error { return errors.New("stale handler") })
	var calls int
	jobs.Register("shared:job", func(context.Context, Context) error { calls++; return nil })
	if _, err := jobs.DispatchDirect(t.Context(), StoredJob{Type: "shared:job"}); err != nil {
		t.Fatal(err)
	}
	chainID, err := coordinator.Chain(NewJob("shared:job", nil)).Dispatch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	batchID, err := coordinator.Batch(NewJob("shared:job", nil)).Dispatch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	chain, err := coordinator.FindChain(t.Context(), chainID)
	if err != nil || !chain.Completed {
		t.Fatalf("chain = %+v, err = %v", chain, err)
	}
	batch, err := coordinator.FindBatch(t.Context(), batchID)
	if err != nil || !batch.Completed || batch.Processed != 1 {
		t.Fatalf("batch = %+v, err = %v", batch, err)
	}
	if calls != 3 {
		t.Fatalf("shared handler calls = %d, want 3", calls)
	}
}
