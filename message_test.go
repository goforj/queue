package queue

import (
	"context"
	"reflect"
	"testing"

	"github.com/goforj/queue/internal/job"
)

// TestNewMessageCopiesPayload verifies both constructor and accessor isolation across adapter boundaries.
func TestNewMessageCopiesPayload(t *testing.T) {
	payload := []byte(`{"id":7}`)
	message := NewMessage("emails:send", payload)
	payload[0] = 'X'

	var decoded struct {
		ID int `json:"id"`
	}
	if err := message.Bind(&decoded); err != nil {
		t.Fatalf("bind message: %v", err)
	}
	if decoded.ID != 7 {
		t.Fatalf("bound id = %d, want 7", decoded.ID)
	}

	returned := message.PayloadBytes()
	returned[0] = 'Y'
	if got := string(message.PayloadBytes()); got != `{"id":7}` {
		t.Fatalf("message payload = %s, want isolated original", got)
	}
}

// TestMessageJobRoundTrip preserves dispatch metadata and isolated payload across the executor boundary.
func TestMessageJobRoundTrip(t *testing.T) {
	for _, payload := range [][]byte{nil, {}, []byte(`{"month":7}`)} {
		message := NewMessage("reports:build", payload)
		message.SchemaVersion = 1
		message.DispatchID = "dsp_1"
		message.JobID = "job_1"
		message.Attempt = 3
		if roundTrip := messageFromJob(messageToJob(message)); !reflect.DeepEqual(roundTrip, message) {
			t.Fatalf("message round trip = %+v, want %+v", roundTrip, message)
		}
	}
}

// TestJobMiddlewareAdapterPreservesMessageReplacement keeps middleware free to replace payload and dispatch context.
func TestJobMiddlewareAdapterPreservesMessageReplacement(t *testing.T) {
	adapter := jobMiddlewareAdapter{middleware: MiddlewareFunc(func(ctx context.Context, message Message, next Next) error {
		replacement := NewMessage("replacement:type", []byte(`{"replacement":true}`))
		replacement.SchemaVersion = message.SchemaVersion
		replacement.DispatchID = message.DispatchID
		replacement.JobID = message.JobID
		replacement.Attempt = message.Attempt + 1
		return next(ctx, replacement)
	})}
	input := job.NewContext(1, "dsp_1", "job_1", 2, "original:type", []byte(`{"original":true}`))
	var received job.Context
	if err := adapter.Handle(t.Context(), input, func(_ context.Context, message job.Context) error { received = message; return nil }); err != nil {
		t.Fatal(err)
	}
	if received.JobType != "replacement:type" || received.Attempt != 3 || received.DispatchID != input.DispatchID || received.JobID != input.JobID {
		t.Fatalf("replacement metadata = %+v", received)
	}
	if string(received.PayloadBytes()) != `{"replacement":true}` {
		t.Fatalf("replacement payload = %s", received.PayloadBytes())
	}
}
