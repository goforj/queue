package driverbridge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/goforj/queue"
	"github.com/goforj/queue/internal/runtimehook"
)

type descriptorBackend struct {
	nativeBackendStub
	routes     []string
	dispatches int
}

// Register records exactly which delivery routes root construction installs.
func (b *descriptorBackend) Register(name string, _ queue.Handler) { b.routes = append(b.routes, name) }

// Dispatch counts acceptance for ordinary delivery.
func (b *descriptorBackend) Dispatch(context.Context, queue.Job) error { b.dispatches++; return nil }

// newDescriptorBackend creates a resource with a driver identity outside the built-in catalog.
func newDescriptorBackend() *descriptorBackend {
	return &descriptorBackend{nativeBackendStub: nativeBackendStub{externalBackendStub: externalBackendStub{driver: "test-native"}}}
}

// TestDescriptorValidatesTypedSettingsOnce proves explicit nil overrides and
// configured execution options reach the validator before any route is installed.
func TestDescriptorValidatesTypedSettingsOnce(t *testing.T) {
	backend := newDescriptorBackend()
	rejected := errors.New("clock override unsupported")
	var calls int
	_, err := NewQueue(queue.Config{Driver: backend.Driver()}, nil, runtimehook.Descriptor{
		Backend: backend,
		ValidateSettings: func(settings runtimehook.Settings) error {
			calls++
			if !settings.ClockSupplied || settings.Clock != nil || settings.Workers != 3 || !settings.MiddlewareSupplied || !settings.ObserverSupplied || !settings.DecoratorSupplied || !settings.LegacyEnvelopeSupplied || !settings.LegacyDirectEnvelope {
				t.Fatalf("settings lost provenance: %+v", settings)
			}
			return rejected
		},
	}, queue.WithClock(nil), queue.WithWorkers(3), queue.WithMiddleware(), queue.WithObserver(nil), queue.WithHandlerContextDecorator(nil), queue.WithLegacyDirectEnvelope())
	if !errors.Is(err, rejected) || calls != 1 || len(backend.routes) != 0 {
		t.Fatalf("validation err=%v calls=%d routes=%v", err, calls, backend.routes)
	}
}

// TestDescriptorHookFailures preserves explicit bridge failures instead of
// silently constructing a queue through a capability-erasing legacy path.
func TestDescriptorHookFailures(t *testing.T) {
	original := runtimehook.BuildQueueFromDescriptor
	t.Cleanup(func() { runtimehook.BuildQueueFromDescriptor = original })
	backend := newDescriptorBackend()
	descriptor := runtimehook.Descriptor{Backend: backend}
	runtimehook.BuildQueueFromDescriptor = nil
	if _, err := NewQueue(queue.Config{Driver: backend.Driver()}, nil, descriptor); err == nil || !strings.Contains(err.Error(), "descriptor hook is not registered") {
		t.Fatalf("unregistered hook=%v", err)
	}
	runtimehook.BuildQueueFromDescriptor = func(any, any, runtimehook.Descriptor, []any) (any, error) { return 42, nil }
	if _, err := NewQueue(queue.Config{Driver: backend.Driver()}, nil, descriptor); err == nil || !strings.Contains(err.Error(), "returned int") {
		t.Fatalf("invalid hook return=%v", err)
	}
	if _, err := NewQueue(queue.Config{}, nil, runtimehook.Descriptor{}); err == nil {
		t.Fatal("nil backend accepted")
	}
}

// descriptorLifecycle supplies explicit owner identity and a test-controlled terminal channel.
type descriptorLifecycle struct {
	binding   *runtimehook.Binding
	done      chan struct{}
	budget    time.Duration
	err       error
	configErr error
	workers   int
}

// Binding pins lifecycle ownership to the root-selected runtime and executor.
func (l *descriptorLifecycle) Binding() *runtimehook.Binding { return l.binding }

// Done exposes only terminal physical-worker failure.
func (l *descriptorLifecycle) Done() <-chan struct{} { return l.done }

// Err preserves the terminal driver category through Queue.Run.
func (l *descriptorLifecycle) Err() error { return l.err }

// ShutdownTimeout defines one aggregate cleanup budget.
func (l *descriptorLifecycle) ShutdownTimeout() time.Duration { return l.budget }

// SetWorkers records the root's explicit capacity forwarding.
func (l *descriptorLifecycle) SetWorkers(count int) { l.workers = count }

// ConfigurationError exposes deferred fluent validation without losing cleanup ownership.
func (l *descriptorLifecycle) ConfigurationError() error { return l.configErr }

// TestDescriptorRejectsInvalidLifecycle prevents silently unowned fatal channels and shutdown budgets.
func TestDescriptorRejectsInvalidLifecycle(t *testing.T) {
	failure := errors.New("factory failed")
	for _, scenario := range []string{"nil", "binding", "channel", "budget", "factory"} {
		t.Run(scenario, func(t *testing.T) {
			backend := newDescriptorBackend()
			_, err := NewQueue(queue.Config{Driver: backend.Driver()}, nil, runtimehook.Descriptor{Backend: backend, NewLifecycle: func(binding *runtimehook.Binding) (runtimehook.DriverLifecycle, error) {
				l := &descriptorLifecycle{binding: binding, done: make(chan struct{}), budget: time.Second}
				switch scenario {
				case "nil":
					return nil, nil
				case "binding":
					l.binding = runtimehook.NewBinding(nil, nil, "other")
				case "channel":
					l.done = nil
				case "budget":
					l.budget = 0
				case "factory":
					return nil, failure
				}
				return l, nil
			}})
			if err == nil {
				t.Fatal("invalid lifecycle accepted")
			}
		})
	}
}

// TestDescriptorRunPropagatesFatalAndKeepsCleanup exercises the root public lifecycle independently of any SDK.
func TestDescriptorRunPropagatesFatalAndKeepsCleanup(t *testing.T) {
	backend := newDescriptorBackend()
	fatal := errors.New("driver stopped")
	var lifecycle *descriptorLifecycle
	q, err := NewQueue(queue.Config{Driver: backend.Driver()}, nil, runtimehook.Descriptor{Backend: backend, NewLifecycle: func(binding *runtimehook.Binding) (runtimehook.DriverLifecycle, error) {
		lifecycle = &descriptorLifecycle{binding: binding, done: make(chan struct{}), budget: time.Second, err: fatal}
		return lifecycle, nil
	}}, queue.WithWorkers(3))
	if err != nil {
		t.Fatal(err)
	}
	if lifecycle.workers != 3 {
		t.Fatal("capacity was not forwarded")
	}
	close(lifecycle.done)
	if err := q.Run(t.Context()); !errors.Is(err, fatal) {
		t.Fatalf("fatal lost: %v", err)
	}
	if !backend.stopped {
		t.Fatal("fatal return skipped physical shutdown")
	}
}

// TestDescriptorRegistersOnlyJobDelivery ensures construction has no orchestration routes or state.
func TestDescriptorRegistersOnlyJobDelivery(t *testing.T) {
	backend := newDescriptorBackend()
	q, err := NewQueueFromDriver(queue.Config{Driver: backend.Driver()}, nil, backend, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Shutdown(context.Background())
	if err := q.StartWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(backend.routes) != 1 || backend.routes[0] != "bus:job" {
		t.Fatalf("job routes = %v", backend.routes)
	}
	q.Register("reports:build", func(context.Context, queue.Message) error { return nil })
	if _, err := q.Dispatch(t.Context(), queue.NewJob("reports:build")); err != nil {
		t.Fatal(err)
	}
	if backend.dispatches != 1 {
		t.Fatalf("dispatches = %d", backend.dispatches)
	}
}
