// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cputier"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// validatePlacement checks placement: priority, when set, is an integer
// literal that fits an int32 or a CEL expression over `trigger` yielding an
// integer (the same language as concurrency.priority); cpu_weight, when set,
// is within the kernel's cpu.weight range (1-10000); tier, when set, is a
// valid CPU tier name, and one no machine configures by default is warned
// about (it runs in a machine's default tier unless the machine lists it);
// min_free_disk, when set, is a size or a CEL expression yielding one, and
// disk_per_run a size (triggerspec.CompileMinFreeDisk, ParseDiskSize);
// and at least one is set. The YAML parser checks the literals too; this
// covers proto and builder callers.
func validatePlacement(wf *reliantv1.Workflow, result *Result) {
	placement := wf.GetPlacement()
	if placement == nil {
		return
	}
	priority := strings.TrimSpace(placement.GetPriority())
	if w := placement.GetCpuWeight(); w != 0 && (w < 1 || w > 10000) {
		result.AddErrorWithSuggestion(CategoryStructure, nil, "placement.cpu_weight",
			fmt.Sprintf("cpu_weight %d is out of range (1 to 10000)", w),
			"set cpu_weight to a cpu.weight from 1 to 10000 (the default is 100), or remove it")
	}
	if tier := placement.GetTier(); tier != "" {
		if err := cputier.ValidName(tier); err != nil {
			result.AddErrorWithSuggestion(CategoryStructure, nil, "placement.tier", err.Error(),
				"set tier to one of "+strings.Join(cputier.WellKnown, ", ")+", or remove it")
		} else if !cputier.IsWellKnown(tier) {
			result.AddWarning(CategoryStructure, nil, "placement.tier",
				fmt.Sprintf("tier %q is not one of %s: a machine runs its commands in its default tier unless its cpu_tiers setting lists it", tier, strings.Join(cputier.WellKnown, ", ")))
		}
	}
	if size := placement.GetMinFreeDisk(); size != "" {
		if _, err := triggerspec.CompileMinFreeDisk(size); err != nil {
			result.AddErrorWithSuggestion(CategoryStructure, nil, "placement.min_free_disk", "min_free_disk: "+err.Error(),
				"min_free_disk is "+triggerspec.DiskSizeHint+", or a CEL expression over `trigger` yielding one, e.g. 'urgent' in trigger.payload.labels ? '30GiB' : '100GiB'")
		}
	}
	if size := placement.GetDiskPerRun(); size != "" {
		if _, err := triggerspec.ParseDiskSize(size); err != nil {
			result.AddErrorWithSuggestion(CategoryStructure, nil, "placement.disk_per_run", "disk_per_run "+err.Error(),
				"set disk_per_run to "+triggerspec.DiskSizeHint+", or remove it")
		}
	}
	if priority == "" {
		if placement.GetCpuWeight() == 0 && placement.GetTier() == "" && placement.GetMinFreeDisk() == "" && placement.GetDiskPerRun() == "" {
			result.AddErrorWithSuggestion(CategoryStructure, nil, "placement.priority", "placement needs priority, cpu_weight, tier, min_free_disk, disk_per_run or several",
				"set priority to an integer (e.g. 10) or a CEL expression over `trigger`, cpu_weight to 1-10000, tier to a CPU tier, min_free_disk or disk_per_run to a size, or remove placement")
		}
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
