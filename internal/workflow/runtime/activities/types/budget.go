// Copyright (c) 2025 Reliant Labs
package types

import (
	"fmt"

	"go.temporal.io/sdk/temporal"
)

// BudgetUnmeasurableErrType is the Temporal error type of a step or loop that
// runs under a spend cap (LoopBudget.max_cost_usd) while its model calls report
// no cost. It ends the run (PauseController.endsRunInsteadOfPausing): going on
// would leave the run looking capped when nothing holds it.
const BudgetUnmeasurableErrType = "BudgetUnmeasurable"

// UnmeasurableBudgetAdvice is what to do about it.
const UnmeasurableBudgetAdvice = "A spend cap works only with Reliant AI as the provider. Use max_minutes or max_tool_calls instead, or run the agent on Reliant AI."

// BudgetUnmeasurable is that error. Never retried, and benign: it is the
// workflow's own setting, not a fault.
func BudgetUnmeasurable(format string, args ...interface{}) error {
	return temporal.NewApplicationErrorWithOptions(fmt.Sprintf(format, args...), BudgetUnmeasurableErrType,
		temporal.ApplicationErrorOptions{NonRetryable: true, Category: temporal.ApplicationErrorCategoryBenign})
}
