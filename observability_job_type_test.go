package queue

import (
	"bytes"
	"testing"
)

// TestResolveObservedJobType verifies the compatibility helper keeps raw and internal job names meaningful.
func TestResolveObservedJobType(t *testing.T) {
	t.Run("plain job type passes through", func(t *testing.T) {
		got := ResolveObservedJobType("monitoring:check", []byte(`{"anything":"ok"}`))
		if got != "monitoring:check" {
			t.Fatalf("expected original job type, got %q", got)
		}
	})

	t.Run("bus wrapper unwraps nested job type", func(t *testing.T) {
		got := ResolveObservedJobType("bus:job", []byte(`{"schema_version":1,"job":{"type":"monitoring:check"}}`))
		if got != "monitoring:check" {
			t.Fatalf("expected unwrapped job type, got %q", got)
		}
	})

	t.Run("retired delivery types stay opaque", func(t *testing.T) {
		got := ResolveObservedJobType("bus:batch:job", []byte(`{"schema_version":1,"job":{"type":"reports:build"}}`))
		if got != "bus:batch:job" {
			t.Fatalf("expected retired delivery type, got %q", got)
		}
	})

	t.Run("invalid payload falls back to raw type", func(t *testing.T) {
		got := ResolveObservedJobType("bus:job", []byte(`{`))
		if got != "bus:job" {
			t.Fatalf("expected fallback raw job type, got %q", got)
		}
	})

	t.Run("missing envelope version falls back to raw type", func(t *testing.T) {
		got := ResolveObservedJobType("bus:job", []byte(`{"job":{"type":"monitoring:check"}}`))
		if got != "bus:job" {
			t.Fatalf("expected raw type for missing schema, got %q", got)
		}
	})

	t.Run("missing nested job type falls back to raw type", func(t *testing.T) {
		got := ResolveObservedJobType("bus:job", []byte(`{"schema_version":1,"job":{}}`))
		if got != "bus:job" {
			t.Fatalf("expected fallback raw job type, got %q", got)
		}
	})

	t.Run("unknown internal-looking job type cannot supply metadata", func(t *testing.T) {
		got := ResolveObservedJobType("bus:tenant", []byte(`{"schema_version":1,"job":{"type":"monitoring:check"}}`))
		if got != "bus:tenant" {
			t.Fatalf("expected raw unknown type, got %q", got)
		}
	})

	t.Run("unknown envelope version cannot supply metadata", func(t *testing.T) {
		got := ResolveObservedJobType("bus:job", []byte(`{"schema_version":2,"job":{"type":"monitoring:check"}}`))
		if got != "bus:job" {
			t.Fatalf("expected raw type for unknown schema, got %q", got)
		}
	})

	t.Run("application payload resembling an envelope is not decoded", func(t *testing.T) {
		got := ResolveObservedJobType("monitoring:check", []byte(`{"schema_version":1,"job":{"type":"spoofed"}}`))
		if got != "monitoring:check" {
			t.Fatalf("expected application type, got %q", got)
		}
	})
}

// TestResolveObservedJobMetadata verifies every observable layer can join one internal delivery to its logical job.
func TestResolveObservedJobMetadata(t *testing.T) {
	payload := []byte(`{"schema_version":1,"dispatch_id":"dsp_1","job_id":"job_1","chain_id":"chn_1","batch_id":"bat_1","job":{"type":"monitoring:check","payload":"eyJpZCI6MX0="}}`)
	metadata := ResolveObservedJobMetadata("bus:job", payload)
	if metadata.JobType != "monitoring:check" {
		t.Fatalf("job type = %q, want monitoring:check", metadata.JobType)
	}
	if metadata.DispatchID != "dsp_1" || metadata.JobID != "job_1" {
		t.Fatalf("correlation metadata is incomplete: %+v", metadata)
	}
	wantKey := ResolveObservedJobMetadata("monitoring:check", []byte(`{"id":1}`)).JobKey
	if metadata.JobKey != wantKey {
		t.Fatalf("logical job key = %q, want %q", metadata.JobKey, wantKey)
	}

	fallback := ResolveObservedJobMetadata("bus:job", []byte(`{`))
	if fallback.JobType != "bus:job" || fallback.DispatchID != "" || fallback.JobKey == "" {
		t.Fatalf("invalid envelope fallback = %+v", fallback)
	}

	unknownType := ResolveObservedJobMetadata("bus:tenant", payload)
	if unknownType.JobType != "bus:tenant" || unknownType.DispatchID != "" || unknownType.JobID != "" {
		t.Fatalf("unknown internal-looking type decoded metadata: %+v", unknownType)
	}

	unknownVersion := ResolveObservedJobMetadata("bus:job", []byte(`{"schema_version":2,"dispatch_id":"spoofed","job":{"type":"monitoring:check"}}`))
	if unknownVersion.JobType != "bus:job" || unknownVersion.DispatchID != "" || unknownVersion.JobID != "" {
		t.Fatalf("unknown schema decoded metadata: %+v", unknownVersion)
	}
}

// TestResolveObservedJobMetadataLogicalKey verifies random envelope IDs cannot fragment telemetry identity or mutate delivered bytes.
func TestResolveObservedJobMetadataLogicalKey(t *testing.T) {
	first := []byte(`{"schema_version":1,"dispatch_id":"dsp_1","job_id":"job_1","job":{"type":"reports:build","payload":"eyJpZCI6MX0="}}`)
	second := []byte(`{"schema_version":1,"dispatch_id":"dsp_2","job_id":"job_2","job":{"type":"reports:build","payload":"eyJpZCI6MX0="}}`)
	original := append([]byte(nil), first...)

	firstMetadata := ResolveObservedJobMetadata("bus:job", first)
	secondMetadata := ResolveObservedJobMetadata("bus:job", second)
	if firstMetadata.JobKey == "" || firstMetadata.JobKey != secondMetadata.JobKey {
		t.Fatalf("logical keys differ across correlation IDs: %q != %q", firstMetadata.JobKey, secondMetadata.JobKey)
	}
	if !bytes.Equal(first, original) {
		t.Fatalf("decoder mutated payload: got %q, want %q", first, original)
	}
}
