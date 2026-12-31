package cli

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/promread"
)

// A Prometheus source that throttles is asked again after its Retry-After
// (exit 8 when --wait runs out), and one that refuses the credential is final.
func TestObsCheckRetriesAThrottlingPrometheus(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	r, ok := checkRetryOf(obsbackend.Undetermined("x").Cause(&promread.StatusError{Host: "prom:9090", Status: http.StatusTooManyRequests, RetryAfter: 30 * time.Second}), now, 1)
	if !ok || r.code != checkReasonRateLimited || r.wait != 30*time.Second || !strings.Contains(r.why, "prom:9090 is throttling") {
		t.Fatalf("429: %+v %v", r, ok)
	}
	r, ok = checkRetryOf(&promread.StatusError{Host: "prom:9090", Status: http.StatusServiceUnavailable}, now, 1)
	if !ok || r.code != "" || r.wait <= 0 || !strings.Contains(r.why, "prom:9090 answered HTTP 503") {
		t.Fatalf("503: %+v %v", r, ok)
	}
	if _, ok := checkRetryOf(&promread.StatusError{Host: "prom:9090", Status: http.StatusUnauthorized}, now, 1); ok {
		t.Error("a refused credential is retried")
	}
	if f := obsbackend.FailureOf(&promread.StatusError{Status: http.StatusForbidden}); f.Class != obsbackend.ClassAuth {
		t.Errorf("403 class %s", f.Class)
	}
}
