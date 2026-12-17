package releasehealth

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func TestUnjudgeable(t *testing.T) {
	quiet := ServiceHealth{Service: "web", Before: WindowStats{Requests: 3}, After: WindowStats{Requests: 1}}
	busy := ServiceHealth{Service: "api", Before: WindowStats{Requests: 900}}
	browser := ServiceHealth{Service: "site", Browser: &BrowserHealth{Before: BrowserStats{PageViews: 900}}}
	baseline := func(p string) []Threshold {
		return []Threshold{{Name: ThresholdRequireBaseline, Value: p, Source: SourceDefault}}
	}
	for _, tc := range []struct {
		name string
		r    Report
		want bool
	}{
		{"no service at all", Report{}, true},
		{"every service quiet before", Report{Services: []ServiceHealth{quiet}}, true},
		{"one service busy before", Report{Services: []ServiceHealth{quiet, busy}}, false},
		{"page views before judge a frontend", Report{Services: []ServiceHealth{browser}}, false},
		{"require_baseline none: the after window alone decides", Report{Services: []ServiceHealth{quiet}, Thresholds: baseline(release.BaselineNone)}, false},
		{"require_baseline every: the after window alone decides", Report{Services: []ServiceHealth{quiet}, Thresholds: baseline(release.BaselineEvery)}, false},
		{"judged by its runs", Report{Runs: &RunHealth{}}, false},
	} {
		if got := tc.r.Unjudgeable(); got != tc.want {
			t.Errorf("%s: Unjudgeable = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestUnjudgeableReason(t *testing.T) {
	if code := UnjudgeableCode(Report{}); code != ReasonNoRequestTelemetry {
		t.Errorf("an empty report: %q", code)
	}
	r := Report{Services: []ServiceHealth{{Service: "web", Before: WindowStats{Requests: 3}, After: WindowStats{Requests: 1}}}}
	if code := UnjudgeableCode(r); code != ReasonThinBaseline {
		t.Errorf("a quiet report: %q", code)
	}
	if why := UnjudgeableWhy(r); !strings.Contains(why, "web had 3 requests") || !strings.Contains(why, "min_requests (") {
		t.Errorf("why = %q", why)
	}
}
