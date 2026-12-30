// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"strings"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// writeCutOffSummary is what a person is told of a step whose write ran out of
// time after it may have gone out (types.WriteCutOffErrType), from the
// failure's text, or "". Like every summary it has no final period: the row
// that shows it goes on with what happens next.
func writeCutOffSummary(errMsg string) string {
	if !strings.Contains(errMsg, types.WriteCutOffMessage) {
		return ""
	}
	summary := types.WriteCutOffMessage
	if strings.Contains(errMsg, summary+types.WriteCutOffResume) {
		summary += types.WriteCutOffResume
	}
	return strings.TrimSuffix(summary, ".")
}
