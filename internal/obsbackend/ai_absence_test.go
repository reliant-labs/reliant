package obsbackend

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// Empty AI windows (a read that succeeded and found no GenAI span) mean the
// service makes no AI call: it is named in not_evaluated, and holds no
// verdict (forge bug 8f41ab95). A read that fails is Undetermined, never
// empty, and still holds it (obs_check_ai.go).
func TestEmptyAIWindowsAreListedNotHeld(t *testing.T) {
	thresholds, err := releasehealth.Resolve(releasehealth.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := releasehealth.Evaluate(releasehealth.Input{
		Windows: releasehealth.Windows{AfterComplete: true},
		Services: []releasehealth.ServiceHealth{{
			Service: "agent",
			Before:  releasehealth.WindowStats{Requests: 1000, P95Ms: 100},
			After:   releasehealth.WindowStats{Requests: 1000, P95Ms: 100},
		}},
		Thresholds: thresholds,
	})
	if base.Verdict != releasehealth.Pass {
		t.Fatalf("expected healthy base report: %+v", base)
	}
	before, after := AIResult{}, AIResult{}
	r := releasehealth.WithAI(base, JoinAIHealth(before.Services, after.Services, ""), nil)
	if r.Verdict != releasehealth.Pass || len(r.Findings) != 0 || len(r.AIHeld()) != 0 {
		t.Fatalf("empty AI windows must not hold a healthy release: %+v", r)
	}
	for _, entry := range r.NotEvaluated {
		if strings.HasPrefix(entry, releasehealth.NotEvaluatedAI) && strings.Contains(entry, "agent") {
			return
		}
	}
	t.Fatalf("missing named AI entry: %v", r.NotEvaluated)
}
