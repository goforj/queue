package job

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/goforj/queue/busruntime"
	"github.com/goforj/queue/internal/jobidentity"
	"github.com/goforj/queue/internal/observation"
)

const (
	eventSchemaVersion = observation.EventSchemaVersion
)

// outcomeFactID uses deterministic identity only when canonical
// correlation distinguishes this logical delivery from unrelated legacy or
// malformed inputs that carry the same type and attempt number.
func outcomeFactID(kind EventKind, outcome attemptOutcome) string {
	if kind != EventJobSucceeded || outcome.envelope.DispatchID == "" || outcome.envelope.JobID == "" {
		return newID("evt")
	}
	return stableFactID(
		kind,
		outcome.envelope.DispatchID,
		outcome.envelope.JobID,
		// Keep the two unused version-one identity fields in the hash.
		"",
		"",
		outcome.envelope.Job.Type,
		storedJobEventKey(outcome.envelope.Job),
		outcome.envelope.Job.Options.Queue,
		fmt.Sprintf("%d", outcome.envelope.Attempt),
	)
}

// stableFactID length-frames logical identity before hashing so a
// redelivery can republish the same truthful fact without inventing an
// unrelated identifier or conflating differently partitioned values.
func stableFactID(kind EventKind, identity ...string) string {
	hash := sha256.New()
	values := make([]string, 0, len(identity)+2)
	values = append(values, fmt.Sprintf("%d", eventSchemaVersion), string(kind))
	values = append(values, identity...)
	var size [8]byte
	for _, value := range values {
		binary.BigEndian.PutUint64(size[:], uint64(len(value)))
		_, _ = hash.Write(size[:])
		_, _ = hash.Write([]byte(value))
	}
	sum := hash.Sum(nil)
	return "evt_" + hex.EncodeToString(sum[:16])
}

// storedJobEventKey keeps job facts on the same logical type-and-payload correlation as queue and worker facts.
func storedJobEventKey(job StoredJob) string {
	return jobidentity.ObservedKey(job.Type, job.Payload)
}

// applyDeliveryAttempt replaces the stale envelope attempt with metadata supplied by the physical worker.
func applyDeliveryAttempt(ctx context.Context, env *envelope) busruntime.DeliveryAttempt {
	if attempt, ok := busruntime.DeliveryAttemptFromContext(ctx); ok {
		env.Attempt = attempt.Number
		return attempt
	}
	return busruntime.DeliveryAttempt{
		Number:   env.Attempt,
		MaxRetry: env.Job.Options.Retry,
	}
}

// StoredJob is the version-one logical job representation stored in a delivery envelope.
type StoredJob struct {
	Type    string     `json:"type"`
	Payload []byte     `json:"payload"`
	Options JobOptions `json:"options"`
}

// toStoredJob validates and serializes an application payload into the stable job representation.
func toStoredJob(job Job) (StoredJob, error) {
	if job.Type == "" {
		return StoredJob{}, errors.New("bus job type is required")
	}
	payload, err := json.Marshal(job.Payload)
	if err != nil {
		return StoredJob{}, err
	}
	return StoredJob{
		Type:    job.Type,
		Payload: payload,
		Options: job.Options,
	}, nil
}

// envelope retains the version-one wire shape for legacy jobs and coordinator deliveries.
type envelope struct {
	Context       json.RawMessage `json:"context,omitempty"`
	SchemaVersion int             `json:"schema_version"`
	DispatchID    string          `json:"dispatch_id"`
	Kind          string          `json:"kind"`
	JobID         string          `json:"job_id"`

	Attempt int       `json:"attempt"`
	Job     StoredJob `json:"job"`

	Error string `json:"error,omitempty"`
}

// newID creates correlation identifiers with the legacy prefix and random hexadecimal shape.
func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}
