package queue

import "github.com/goforj/queue/internal/job"

// logicalJob is the root-facing view of identity and correlation resolved from one physical delivery.
type logicalJob struct {
	jobType    string
	payload    []byte
	dispatchID string
	jobID      string
}

// resolveLogicalJob decodes only the legacy job envelope so identity and telemetry cannot drift onto separate interpretations.
func resolveLogicalJob(rawType string, payload []byte) logicalJob {
	metadata := job.ResolveDelivery(rawType, payload)
	return logicalJob{
		jobType:    metadata.JobType,
		payload:    metadata.Payload,
		dispatchID: metadata.DispatchID,
		jobID:      metadata.JobID,
	}
}
