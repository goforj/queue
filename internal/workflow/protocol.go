package workflow

import (
	"encoding/json"
	"github.com/goforj/queue/internal/job"
)

const (
	// ProtocolSchemaVersion identifies the workflow delivery envelope understood by this version of the library.
	ProtocolSchemaVersion = job.ProtocolSchemaVersion
	// DirectDeliveryType identifies the retained version-one envelope for legacy
	// direct jobs and application types that collide with reserved protocol names.
	DirectDeliveryType = job.DirectDeliveryType
	// ChainNodeDeliveryType identifies one sequential workflow node delivery.
	ChainNodeDeliveryType = job.ChainNodeDeliveryType
	// BatchJobDeliveryType identifies one aggregate workflow member delivery.
	BatchJobDeliveryType = job.BatchJobDeliveryType
	// ContinuationDeliveryType identifies the versioned durable continuation delivery protocol.
	ContinuationDeliveryType = job.ContinuationDeliveryType
	// CallbackDeliveryType identifies one ephemeral workflow callback delivery.
	CallbackDeliveryType = job.CallbackDeliveryType
)

// ResolvedDelivery contains the logical application identity and workflow
// correlation recovered from a physical workflow delivery.
type ResolvedDelivery struct {
	// JobType is the logical application type when a supported envelope provides one, otherwise the physical type.
	JobType string
	// Payload is the logical application payload when a supported envelope provides one, otherwise the physical payload.
	Payload []byte
	// DispatchID correlates deliveries created by the same application dispatch.
	DispatchID string
	// JobID identifies the logical workflow job represented by this delivery.
	JobID string
	// ChainID identifies the owning chain when the delivery belongs to one.
	ChainID string
	// BatchID identifies the owning batch when the delivery belongs to one.
	BatchID string
}

// ResolveDelivery decodes the owned protocol while preserving physical
// identity for unsupported or malformed input.
func ResolveDelivery(deliveryType string, payload []byte) ResolvedDelivery {
	metadata := ResolvedDelivery{JobType: deliveryType, Payload: payload}
	if deliveryType == "" || len(payload) == 0 || !IsDeliveryType(deliveryType) {
		return metadata
	}

	if deliveryType == ContinuationDeliveryType {
		var claim continuationClaim
		if err := json.Unmarshal(payload, &claim); err != nil || claim.Version != 1 || claim.Intent.Job.Type == "" {
			return metadata
		}
		invocation := claim.Intent.Outcome.Invocation
		metadata.JobType = claim.Intent.Job.Type
		metadata.Payload = claim.Intent.Job.Payload
		metadata.DispatchID = invocation.DispatchID
		metadata.JobID = invocation.ID
		if invocation.Trigger.Kind == "chain" {
			metadata.ChainID = invocation.WorkflowID
		} else if invocation.Trigger.Kind == "batch" {
			metadata.BatchID = invocation.WorkflowID
		}
		return metadata
	}
	var envelope struct {
		SchemaVersion int    `json:"schema_version"`
		DispatchID    string `json:"dispatch_id"`
		JobID         string `json:"job_id"`
		ChainID       string `json:"chain_id"`
		BatchID       string `json:"batch_id"`
		Job           struct {
			Type    string `json:"type"`
			Payload []byte `json:"payload"`
		} `json:"job"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil || envelope.SchemaVersion != ProtocolSchemaVersion {
		return metadata
	}

	metadata.DispatchID = envelope.DispatchID
	metadata.JobID = envelope.JobID
	metadata.ChainID = envelope.ChainID
	metadata.BatchID = envelope.BatchID
	if envelope.Job.Type != "" {
		metadata.JobType = envelope.Job.Type
		metadata.Payload = envelope.Job.Payload
	}
	return metadata
}

// IsDeliveryType reports whether a physical job type belongs to the workflow protocol.
func IsDeliveryType(deliveryType string) bool { return job.IsDeliveryType(deliveryType) }
