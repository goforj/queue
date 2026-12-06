package job

const (
	// ProtocolSchemaVersion identifies the workflow delivery envelope understood by this version of the library.
	ProtocolSchemaVersion = 1
	// DirectDeliveryType identifies the retained version-one envelope for legacy
	// direct jobs and application types that collide with reserved protocol names.
	DirectDeliveryType = "bus:job"
	// ChainNodeDeliveryType identifies one sequential workflow node delivery.
	ChainNodeDeliveryType = "bus:chain:node"
	// BatchJobDeliveryType identifies one aggregate workflow member delivery.
	BatchJobDeliveryType = "bus:batch:job"
	// ContinuationDeliveryType identifies the versioned durable continuation delivery protocol.
	ContinuationDeliveryType = "bus:continuation:v1"
	// CallbackDeliveryType identifies one ephemeral workflow callback delivery.
	CallbackDeliveryType = "bus:callback"
)

// IsDeliveryType reports whether a physical job type belongs to the workflow protocol.
func IsDeliveryType(deliveryType string) bool {
	switch deliveryType {
	case DirectDeliveryType, ChainNodeDeliveryType, BatchJobDeliveryType, CallbackDeliveryType, ContinuationDeliveryType:
		return true
	default:
		return false
	}
}
