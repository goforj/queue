package job

import (
	"errors"
	"fmt"

	"github.com/goforj/queue/busruntime"
)

// asRuntime narrows compatibility inputs to the transport contract required by job execution.
func asRuntime(v any) (busruntime.Runtime, error) {
	if v == nil {
		return nil, errors.New("queue is required")
	}
	if q, ok := v.(busruntime.Runtime); ok {
		return q, nil
	}
	return nil, fmt.Errorf("queue does not support bus runtime adapter")
}
