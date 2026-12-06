//go:build integration

package temporal

import (
	"context"
	"crypto/cipher"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goforj/queue"
	"github.com/goforj/queue/driver/temporalqueue"
	"github.com/goforj/queue/queueconfig"
	"go.temporal.io/api/common/v1"
	"go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// contextFixtureKeys models retained decoding keys and a temporary key-service outage using public synthetic keys.
type contextFixtureKeys struct {
	keys        map[byte]cipher.AEAD
	active      atomic.Uint32
	unavailable atomic.Bool
}

// contextFixtureCodec authenticates namespace and workflow identity without placing them in payload metadata.
type contextFixtureCodec struct {
	keys *contextFixtureKeys
	aad  []byte
}

// Encode bounds every plaintext before authenticated encoding with the current fixture key.
func (c *contextFixtureCodec) Encode(payloads []*common.Payload) ([]*common.Payload, error) {
	if c.keys.unavailable.Load() {
		return nil, temporalqueue.ErrAdapterUnavailable
	}
	if len(c.aad) == 0 || len(payloads) > 4 {
		return nil, errors.New("context fixture input rejected")
	}
	result := make([]*common.Payload, len(payloads))
	keyID := byte(c.keys.active.Load())
	aead := c.keys.keys[keyID]
	for i, payload := range payloads {
		if payload == nil || proto.Size(payload) > protectedTestLimit {
			return nil, errors.New("context fixture bytes rejected")
		}
		raw, err := proto.Marshal(payload)
		if err != nil {
			return nil, err
		}
		result[i] = &common.Payload{Metadata: map[string][]byte{"encoding": []byte("queue-test/context-aead"), "key": {keyID}}, Data: aead.Seal(nil, nil, raw, c.aad)}
	}
	return result, nil
}

// Decode authenticates caller context and enforces expanded-byte bounds before protobuf parsing.
func (c *contextFixtureCodec) Decode(payloads []*common.Payload) ([]*common.Payload, error) {
	if c.keys.unavailable.Load() {
		return nil, temporalqueue.ErrAdapterUnavailable
	}
	if len(c.aad) == 0 || len(payloads) > 4 {
		return nil, errors.New("context fixture input rejected")
	}
	result := make([]*common.Payload, len(payloads))
	for i, payload := range payloads {
		if payload == nil || string(payload.Metadata["encoding"]) != "queue-test/context-aead" || len(payload.Metadata["key"]) != 1 || proto.Size(payload) > protectedTestLimit+256 {
			return nil, errors.New("context fixture protection rejected")
		}
		aead, ok := c.keys.keys[payload.Metadata["key"][0]]
		if !ok {
			return nil, errors.New("context fixture key rejected")
		}
		raw, err := aead.Open(nil, nil, payload.Data, c.aad)
		if err != nil || len(raw) > protectedTestLimit {
			return nil, errors.New("context fixture authentication rejected")
		}
		result[i] = &common.Payload{}
		if err := proto.Unmarshal(raw, result[i]); err != nil {
			return nil, errors.New("context fixture plaintext rejected")
		}
	}
	return result, nil
}

// contextFixtureConverter retains authoritative SDK serialization context in every bounded converter copy.
type contextFixtureConverter struct {
	converter.DataConverter
	keys *contextFixtureKeys
}

// DecodingLimits declares bounds independently enforced by the fixture codec.
func (*contextFixtureConverter) DecodingLimits() temporalqueue.SerializationLimits {
	return temporalqueue.SerializationLimits{MaxPayloads: 4, MaxPayloadBytes: 64 << 10, MaxTotalBytes: 256 << 10}
}

// MaxEncodedOverhead reserves protobuf metadata, nonce and authentication tag bytes.
func (*contextFixtureConverter) MaxEncodedOverhead() int { return 256 }

// ValidateProtectedPayload rejects absent or plaintext failure attributes before decoding.
func (c *contextFixtureConverter) ValidateProtectedPayload(payload *common.Payload) error {
	if c.keys.unavailable.Load() {
		return temporalqueue.ErrAdapterUnavailable
	}
	if payload == nil || string(payload.Metadata["encoding"]) != "queue-test/context-aead" || proto.Size(payload) > protectedTestLimit+256 {
		return errors.New("context fixture protection rejected")
	}
	return nil
}

// WithSerializationContext binds SDK payloads to the same namespace and workflow authority.
func (c *contextFixtureConverter) WithSerializationContext(ctx converter.SerializationContext) converter.DataConverter {
	var namespace, id string
	switch ctx := ctx.(type) {
	case converter.WorkflowSerializationContext:
		namespace, id = ctx.Namespace, ctx.WorkflowID
	case converter.ActivitySerializationContext:
		namespace, id = ctx.Namespace, ctx.WorkflowID
	}
	var aad []byte
	if namespace != "" && id != "" {
		aad = []byte(namespace + "\x00" + id)
	}
	return &contextFixtureConverter{keys: c.keys, DataConverter: converter.NewCodecDataConverter(converter.GetDefaultDataConverter(), &contextFixtureCodec{keys: c.keys, aad: aad})}
}

// TestTemporalDriverContextBoundProtection qualifies authenticated context, rotation, availability and pre-entry rejection.
func TestTemporalDriverContextBoundProtection(t *testing.T) {
	requireTemporalServer(t)
	keys := &contextFixtureKeys{keys: map[byte]cipher.AEAD{1: newProtectedTestCodec(t, 1).aead, 2: newProtectedTestCodec(t, 2).aead}}
	keys.active.Store(1)
	dc := &contextFixtureConverter{keys: keys}
	dc.DataConverter = converter.NewCodecDataConverter(converter.GetDefaultDataConverter(), &contextFixtureCodec{keys: keys})
	failures, err := temporalqueue.NewProtectedFailureConverter(dc)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("driver-context-%d", time.Now().UnixNano())
	logger := &secretLogger{}
	q, err := temporalqueue.NewWithConfig(temporalqueue.Config{DriverBaseConfig: queueconfig.DriverBaseConfig{DefaultQueue: name}, ClientOptions: client.Options{HostPort: temporalAddress, DataConverter: dc, FailureConverter: failures, Logger: logger}, DefaultActivityTimeout: 5 * time.Second, ShutdownTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Shutdown(context.Background())
	const secret = "synthetic-context-private-value-792513"
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	q.Register("business", func(_ context.Context, m queue.Message) error {
		if string(m.PayloadBytes()) != secret {
			t.Error("context-bound business input lost")
		}
		calls.Add(1)
		close(entered)
		<-release
		return nil
	})
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := q.Dispatch(t.Context(), queue.NewJob("business").Payload([]byte(secret)))
	id := result.DispatchID
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("context-bound business never entered")
	}
	keys.active.Store(2)
	close(release)
	sdk, _ := temporalqueue.Client(q)
	if err := sdk.GetWorkflow(t.Context(), id, "").Get(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	keys.unavailable.Store(true)
	_, unavailableErr := q.Dispatch(t.Context(), queue.NewJob("business").Payload([]byte(secret)))
	if unavailableErr == nil {
		t.Fatal("key outage accepted dispatch")
	}
	keys.unavailable.Store(false)
	if err := sdk.GetWorkflow(t.Context(), id, "").Get(t.Context(), nil); err != nil {
		t.Fatal("key recovery failed", err)
	}
	recorded := readRoutingHistory(t, t.Context(), sdk, id, "")
	start := recorded.Events[0].GetWorkflowExecutionStartedEventAttributes()
	wrongID := id + "-wrong-aad"
	_, err = sdk.WorkflowService().StartWorkflowExecution(t.Context(), &workflowservice.StartWorkflowExecutionRequest{
		Namespace: "default", WorkflowId: wrongID, WorkflowType: start.WorkflowType,
		TaskQueue: &taskqueue.TaskQueue{Name: name}, Input: start.Input, RequestId: wrongID,
		WorkflowExecutionTimeout: durationpb.New(10 * time.Second),
		RetryPolicy:              &common.RetryPolicy{MaximumAttempts: 3, InitialInterval: durationpb.New(time.Second)},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = sdk.GetWorkflow(t.Context(), wrongID, "").Get(t.Context(), nil)
	var application *temporal.ApplicationError
	if !errors.As(err, &application) || !application.NonRetryable() {
		t.Fatalf("copied job input did not close terminally: %v", err)
	}
	wrongHistory := readRoutingHistory(t, t.Context(), sdk, wrongID, "")
	if attempt := wrongHistory.Events[0].GetWorkflowExecutionStartedEventAttributes().Attempt; attempt != 1 || calls.Load() != 1 {
		t.Fatalf("copied job input reached retries or handler: attempt=%d calls=%d", attempt, calls.Load())
	}
	logger.mu.Lock()
	defer logger.mu.Unlock()
	if strings.Contains(logger.text.String(), secret) {
		t.Fatal("context protection leaked SDK diagnostics")
	}
}
