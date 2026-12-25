package validation

import (
	"fmt"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// validateNodeStallWatchdog holds Node.stall_watchdog to its closed set and to
// run nodes. A keep-alive is a command that runs beside the work; on any other
// kind (an agent, a loop, a gate) the setting would hide the work itself from
// the stall watchdog, which would then stop a healthy run.
func validateNodeStallWatchdog(node *reliantv1.Node, nodePath []string, result *Result) {
	switch v := node.GetStallWatchdog(); {
	case v == "":
	case v != model.StallWatchdogIgnore:
		result.AddErrorWithSuggestion(CategoryStructure, nodePath, "stall_watchdog",
			fmt.Sprintf("unknown stall_watchdog %q", v),
			"the only value is "+model.StallWatchdogIgnore+"; remove the key to count the node as work")
	case node.GetType() != model.NodeTypeRun:
		result.AddErrorWithSuggestion(CategoryStructure, nodePath, "stall_watchdog",
			fmt.Sprintf("stall_watchdog is only valid on a run node, not on a %s node", node.GetType()),
			"remove stall_watchdog, or set it on the run node that keeps the lease alive")
	}
}
