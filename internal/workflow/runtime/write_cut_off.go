// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"strings"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// writeCutOffSummary is what a person is told of a step whose write was cut
// off after it may have gone out (types.WriteCutOffErrType), from the
// failure's text, or "". Like every summary it has no final period: the row
// that shows it goes on with what happens next.
func writeCutOffSummary(errMsg string) string {
	for _, summary := range []string{types.WriteCutOffMessage, types.WriteForgottenMessage} {
		if !strings.Contains(errMsg, summary) {
			continue
		}
		if strings.Contains(errMsg, summary+types.WriteCutOffResume) {
			summary += types.WriteCutOffResume
		}
		return strings.TrimSuffix(summary, ".")
	}
	return ""
}
