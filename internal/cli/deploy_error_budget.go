package cli

import (
	"fmt"
	"io"
)

// noteErrorBudgetFlags says what `--override-error-budget` and `--slo-fix`
// did on an env whose ledger is not a control plane: nothing. Only a control
// plane judges delivery_policy.error_budget (forge refuses an enforcing one
// anywhere else at render, release.BundleReader.CheckErrorBudget), so on any
// other ledger there is no refusal to override and no freeze to admit a fix
// through. The hosted ledger sends both on the promotion (hosted_ledger.go).
func noteErrorBudgetFlags(w io.Writer, env string, hosted bool, g appendGuard) {
	if hosted {
		return
	}
	for _, f := range []struct{ flag, reason string }{
		{"--override-error-budget", g.ErrorBudgetOverrideReason},
		{"--slo-fix", g.SloFixReason},
	} {
		if f.reason != "" {
			fmt.Fprintf(w, "[deploy] Note: %s: %s's ledger is not a control plane, and only a control plane judges an error budget, so it changes nothing here\n", f.flag, env)
		}
	}
}
