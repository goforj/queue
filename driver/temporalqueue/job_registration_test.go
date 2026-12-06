package temporalqueue

import (
	"reflect"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// jobRegistryFixture records protocol registration without creating polling workers.
type jobRegistryFixture struct {
	worker.Worker
	names []string
	fail  bool
}

// RegisterWorkflowWithOptions captures the exact durable workflow identity.
func (r *jobRegistryFixture) RegisterWorkflowWithOptions(_ interface{}, options workflow.RegisterOptions) {
	if r.fail {
		panic("private SDK registration diagnostic")
	}
	r.names = append(r.names, options.Name)
}

// RegisterActivityWithOptions captures the exact durable activity identity.
func (r *jobRegistryFixture) RegisterActivityWithOptions(_ interface{}, options activity.RegisterOptions) {
	r.names = append(r.names, options.Name)
}

// TestJobWorkerRegistrationOnlyInstallsJobTransport prevents application workflow hosting from returning.
func TestJobWorkerRegistrationOnlyInstallsJobTransport(t *testing.T) {
	for role, expected := range map[string][]string{
		"combined": {jobWorkflowType, deliveryActivityType},
		"workflow": {jobWorkflowType},
		"activity": {deliveryActivityType},
	} {
		t.Run(role, func(t *testing.T) {
			b := &backend{clientBinding: &ClientBinding{}}
			registry := &jobRegistryFixture{}
			if err := b.registerJobWorker(registry, role); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(registry.names, expected) {
				t.Fatalf("unexpected registered protocol: %v", registry.names)
			}
		})
	}
	b := &backend{clientBinding: &ClientBinding{}}
	if err := b.registerJobWorker(&jobRegistryFixture{fail: true}, "combined"); err == nil || err.Error() != "Temporal SDK registration rejected" {
		t.Fatal("unsafe registration failure", err)
	}
}
