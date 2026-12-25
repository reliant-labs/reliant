// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// Only a handler that uses the machine waits for one: a notification is still
// cut off at five minutes.
func TestHandlerTimeoutIsLongerOnlyForAMachine(t *testing.T) {
	t.Parallel()
	const head = "name: w\nentry: [a]\nnodes:\n  - id: a\n    type: compute\n    outputs: {n: \"{{ 1 }}\"}\nfinally:\n  entry: [h]\n  nodes:\n"
	for name, tc := range map[string]struct {
		handler string
		want    time.Duration
	}{
		"message": {"    - id: h\n      type: save_message\n      args: {role: assistant, content: done}\n", 5 * time.Minute},
		"run":     {"    - id: h\n      type: run\n      command: \"true\"\n", 37 * time.Minute},
		"run inside an inline body": {
			"    - id: h\n      type: workflow\n      inline:\n        entry: [r]\n        nodes:\n          - id: r\n            type: run\n            command: \"true\"\n", 37 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			wf, err := wfyaml.ParseWorkflow([]byte(head + tc.handler))
			require.NoError(t, err)
			assert.Equal(t, tc.want, handlerTimeout(wf.GetFinally()))
		})
	}
}
