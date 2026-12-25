// Copyright (c) 2026 Reliant Labs
package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStallWatchdogValidation(t *testing.T) {
	for _, tc := range []struct{ name, node, want string }{
		{"ignore on a run node", `  - {id: n, type: run, command: beat, stall_watchdog: ignore}`, ""},
		{"unset", `  - {id: n, type: run, command: beat}`, ""},
		{"another value", `  - {id: n, type: run, command: beat, stall_watchdog: "off"}`, `unknown stall_watchdog "off"`},
		{"not a run node", `  - id: n
    type: workflow
    stall_watchdog: ignore
    inline:
      name: body
      entry: [b]
      nodes:
        - {id: b, type: run, command: make}`, "stall_watchdog is only valid on a run node, not on a workflow node"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := computeFindings(t, preflightWorkflow(tc.node))
			if tc.want == "" {
				assert.Empty(t, messages(errs))
				return
			}
			assert.True(t, hasFinding(errs, tc.want), "%v", messages(errs))
		})
	}
}
