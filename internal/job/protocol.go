package job

import "encoding/json"

const (
	// schemaVersion identifies the version-one job envelope.
	schemaVersion = 1
	// DirectDeliveryType identifies the retained version-one envelope for ordinary jobs.
	DirectDeliveryType = "bus:job"
)

// IsReservedDeliveryType identifies internal type names that cannot use direct
// registration. Keeping the retired names reserved prevents application handlers
// from picking up old messages with the same physical type.
func IsReservedDeliveryType(deliveryType string) bool {
	switch deliveryType {
	case DirectDeliveryType, "bus:chain:node", "bus:batch:job", "bus:callback", "bus:continuation:v1":
		return true
	default:
		return false
	}
}

// supportsLegacyJob accepts version-one jobs, including envelopes that omit the kind.
func (e envelope) supportsLegacyJob() bool {
	return e.SchemaVersion == schemaVersion && (e.Kind == "" || e.Kind == "job")
}

// ResolvedDelivery carries the identity and payload of an ordinary delivery.
type ResolvedDelivery struct {
	JobType    string
	Payload    []byte
	DispatchID string
	JobID      string
}

// ResolveDelivery decodes retained ordinary envelopes and leaves other payloads opaque.
func ResolveDelivery(deliveryType string, payload []byte) ResolvedDelivery {
	result := ResolvedDelivery{JobType: deliveryType, Payload: payload}
	if deliveryType != DirectDeliveryType {
		return result
	}
	var delivery envelope
	if err := json.Unmarshal(payload, &delivery); err != nil || !delivery.supportsLegacyJob() {
		return result
	}
	result.DispatchID = delivery.DispatchID
	result.JobID = delivery.JobID
	if delivery.Job.Type != "" {
		result.JobType = delivery.Job.Type
		result.Payload = delivery.Job.Payload
	}
	return result
}
