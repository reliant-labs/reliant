// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// validatePlacement checks placement.priority: an integer literal that fits
// an int32, or a CEL expression over `trigger` yielding an integer (the same
// language as concurrency.priority). The YAML parser checks the literal too;
// this covers proto and builder callers.
func validatePlacement(wf *reliantv1.Workflow, result *Result) {
	placement := wf.GetPlacement()
	if placement == nil {
		return
	}
	priority := strings.TrimSpace(placement.GetPriority())
	if priority == "" {
		result.AddErrorWithSuggestion(CategoryStructure, nil, "placement.priority", "placement needs priority",
			"set priority to an integer (e.g. 10) or a CEL expression over `trigger`, or remove placement")
		return
	}
	if n, err := strconv.ParseInt(priority, 10, 64); err == nil {
		if n < math.MinInt32 || n > math.MaxInt32 {
			result.AddError(CategoryStructure, nil, "placement.priority",
				fmt.Sprintf("priority %d is out of range (%d to %d)", n, math.MinInt32, math.MaxInt32))
		}
		return
	}
	if _, err := triggerspec.CompileConcurrencyPriority(priority); err != nil {
		result.AddErrorWithSuggestion(CategoryStructure, nil, "placement.priority", err.Error(),
			"priority is an integer or a CEL expression over `trigger` yielding one, e.g. 'urgent' in trigger.payload.labels ? 10 : 0")
	}
}
