package releasehealth

// AN AFTER WINDOW THAT CAN NEVER DECIDE. Traffic proves a release good only
// by comparison: under require_baseline any (the default) a service is
// compared when BOTH windows reach min_requests (baseline.go). The before
// window is complete the moment the release is promoted, so when no service's
// before window reached min_requests — in requests or in page views — no
// after window, however long it runs, can bring a request or browser figure
// into the verdict. PASS is out of reach; only an absolute finding (a new or
// regressed issue, a firing alert, a restart, a failed probe) can still move
// it, to FAIL.
//
// A quiet site's deploy used to wait out the whole after window (15m by
// default) to learn what its first read already proved: INCONCLUSIVE,
// thin_baseline or no_request_telemetry. [Report.Unjudgeable] is how a caller
// knows at the first read, and [UnjudgeableCode] / [UnjudgeableWhy] say it in
// the vocabulary of a closed window. The control plane still judges the
// window when it closes, so a late absolute finding still raises its alert.

import (
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// Unjudgeable reports whether r's traffic can never decide its verdict: the
// policy is require_baseline any, r is not judged by its runs, and no service
// reached min_requests requests or page views in the before window. An empty
// report (no service at all) is unjudgeable too. A report with health
// evidence (health.go) never is. Under none or every the
// after window alone can still matter (Judgeable), so it is never true there.
func (r Report) Unjudgeable() bool {
	if r.Runs != nil || r.Health != nil {
		return false // judged by its runs, or able to be by its health checks
	}
	if gaugeOf(r.Thresholds).policy != release.BaselineAny {
		return false
	}
	for _, s := range r.Services {
		if requests, browser := r.Judgeable(s); requests || browser {
			return false
		}
	}
	return true
}

// UnjudgeableCode is the INCONCLUSIVE reason an unjudgeable report reaches
// once its after window closes, whatever traffic the window brings:
// [ReasonNoRequestTelemetry] when no service sent anything yet, else
// [ReasonThinBaseline].
func UnjudgeableCode(r Report) string {
	if r.NoRequestTelemetry() {
		return ReasonNoRequestTelemetry
	}
	return ReasonThinBaseline
}

// UnjudgeableWhy is [UnjudgeableCode] in a sentence: which services were too
// quiet before the promotion, with their counts.
func UnjudgeableWhy(r Report) string {
	if r.NoRequestTelemetry() {
		return noRequestTelemetryWhy(r)
	}
	g := gaugeOf(r.Thresholds)
	var parts []string
	for _, s := range r.Services {
		part := fmt.Sprintf("%s had %d requests", s.Service, s.Before.Requests)
		if s.Browser != nil {
			part += fmt.Sprintf(" and %d page views", s.Browser.Before.PageViews)
		}
		parts = append(parts, part)
	}
	const shown = 3
	if len(parts) > shown {
		parts = append(parts[:shown], fmt.Sprintf("%d more", len(parts)-shown))
	}
	return fmt.Sprintf("the before window is too thin to compare against: %s before the promotion, below min_requests (%d), "+
		"so no after window can judge error rate, latency or page loads against a baseline",
		strings.Join(parts, "; "), g.minRequests)
}
