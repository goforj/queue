package queue

import (
	"encoding/json"
)

// Message is the delivered logical job message passed to queue handlers and middleware.
// Its exported fields carry dispatch correlation metadata while its payload remains
// isolated behind PayloadBytes and Bind.
// @group Queue
type Message struct {
	SchemaVersion int
	DispatchID    string
	JobID         string
	Attempt       int
	JobType       string
	payload       []byte
}

// NewMessage creates a logical queue message from an application job type and exact payload bytes.
// The payload is copied so callers can safely reuse or mutate their input buffer.
// @group Constructors
func NewMessage(jobType string, payload []byte) Message {
	return Message{
		JobType: jobType,
		payload: cloneJobPayload(payload),
	}
}

// PayloadBytes returns an isolated copy of the raw job payload.
// @group Queue
func (m Message) PayloadBytes() []byte {
	return cloneJobPayload(m.payload)
}

// Bind unmarshals the raw job payload into dst.
// @group Queue
func (m Message) Bind(dst any) error {
	return json.Unmarshal(m.payload, dst)
}

// PayloadAs unmarshals the delivered payload and returns it as T.
// @group Queue
//
// Example: typed message payload
//
//	type EmailPayload struct {
//		To string `json:"to"`
//	}
//	message := queue.NewMessage("emails:send", []byte(`{"to":"user@example.com"}`))
//	payload, err := message.PayloadAs[EmailPayload]()
//	fmt.Println(err == nil, payload.To)
//	// true user@example.com
func (m Message) PayloadAs[T any]() (T, error) {
	var out T
	err := m.Bind(&out)
	return out, err
}

// DispatchResult identifies an accepted logical dispatch.
// @group Queue
type DispatchResult struct {
	DispatchID string
}
