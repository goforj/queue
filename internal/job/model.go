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
	schemaVersion      = ProtocolSchemaVersion
	eventSchemaVersion = observation.EventSchemaVersion
	internalJob        = DirectDeliveryType
)

// OutcomeFactID uses deterministic identity only when canonical
// correlation distinguishes this logical delivery from unrelated legacy or
// malformed inputs that carry the same type and attempt number.
func OutcomeFactID(kind EventKind, outcome Outcome) string {
	if kind != EventJobSucceeded || outcome.Envelope.DispatchID == "" || outcome.Envelope.JobID == "" {
		return NewID("evt")
	}
	return StableWorkflowFactID(
		kind,
		outcome.Envelope.DispatchID,
		outcome.Envelope.JobID,
		outcome.Envelope.ChainID,
		outcome.Envelope.BatchID,
		outcome.Envelope.Job.Type,
		StoredJobEventKey(outcome.Envelope.Job),
		outcome.Envelope.Job.Options.Queue,
		fmt.Sprintf("%d", outcome.Envelope.Attempt),
	)
}

// StableWorkflowFactID length-frames logical identity before hashing so a
// redelivery can republish the same truthful fact without inventing an
// unrelated identifier or conflating differently partitioned values.
func StableWorkflowFactID(kind EventKind, identity ...string) string {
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

// StoredJobEventKey keeps workflow facts on the same logical type-and-payload correlation as queue and worker facts.
func StoredJobEventKey(job StoredJob) string {
	return jobidentity.ObservedKey(job.Type, job.Payload)
}

// ApplyDeliveryAttempt replaces the stale envelope attempt with metadata supplied by the physical worker.
func ApplyDeliveryAttempt(ctx context.Context, env *Envelope) busruntime.DeliveryAttempt {
	if attempt, ok := busruntime.DeliveryAttemptFromContext(ctx); ok {
		env.Attempt = attempt.Number
		return attempt
	}
	return busruntime.DeliveryAttempt{
		Number:   env.Attempt,
		MaxRetry: env.Job.Options.Retry,
	}
}

// EventWaitsForDeliverySettlement identifies positive workflow facts that would be false if broker acknowledgement remains unresolved.
func EventWaitsForDeliverySettlement(kind EventKind) bool {
	switch kind {
	case EventJobSucceeded,
		EventChainAdvanced,
		EventChainCompleted,
		EventBatchProgressed,
		EventBatchCompleted,
		EventCallbackSucceeded:
		return true
	default:
		return false
	}
}

// StoredJob is the version-one logical job representation embedded in workflow state and delivery envelopes.
type StoredJob struct {
	Type    string     `json:"type"`
	Payload []byte     `json:"payload"`
	Options JobOptions `json:"options"`
}

// ToStoredJob validates and serializes an application payload into the stable workflow representation.
func ToStoredJob(job Job) (StoredJob, error) {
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

// Envelope retains the version-one wire shape for legacy jobs and coordinator deliveries.
type Envelope struct {
	Context       json.RawMessage `json:"context,omitempty"`
	SchemaVersion int             `json:"schema_version"`
	DispatchID    string          `json:"dispatch_id"`
	Kind          string          `json:"kind"`
	JobID         string          `json:"job_id"`
	ChainID       string          `json:"chain_id,omitempty"`
	BatchID       string          `json:"batch_id,omitempty"`
	NodeID        string          `json:"node_id,omitempty"`
	Attempt       int             `json:"attempt"`
	Job           StoredJob       `json:"job"`
	CallbackKind  string          `json:"callback_kind,omitempty"`
	Error         string          `json:"error,omitempty"`
}

// NewID creates correlation identifiers with the legacy prefix and random hexadecimal shape.
func NewID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}
