package obsbackend

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

// TestMapCloudErrorNamesTheLimitThatRefused: every ResourceExhausted used to
// read "the query quota is exhausted; retry later", so a read refused for too
// much data was retried forever and a throttled one waited out an hour
// (agent report 855d1b57 asked for a quota refusal an agent can act on).
func TestMapCloudErrorNamesTheLimitThatRefused(t *testing.T) {
	quota := ceWith("resource_exhausted", "obs_query_quota", 429, "")
	quota.Details = []cloud.ErrorDetail{{Type: "controlplane.v1.QueryQuotaExhausted", Debug: json.RawMessage(`{"resetsAt":"2026-11-01T10:00:00Z"}`)}}
	throttled := ceWith("resource_exhausted", "rate_limited", 429, "")
	throttled.Header.Set("Retry-After", "30")
	for _, tc := range []struct {
		name string
		err  *cloud.Error
		want string
	}{
		{"quota with its refill", quota, "the control plane's query quota is exhausted; it refills at 2026-11-01T10:00:00Z"},
		{"quota saying nothing", ceWith("resource_exhausted", "obs_query_quota", 429, ""), "the control plane's query quota is exhausted; retry later"},
		{"throttled", throttled, "the control plane is throttling this caller; retry in 30s"},
		{"in flight", ceWith("resource_exhausted", "in_flight_limit", 429, ""), "too many of this caller's reads are in flight at once; retry when one finishes"},
		{"too much data", ceWith("resource_exhausted", "", 429, "query touched too much data"), "narrow it"},
	} {
		err := MapCloudError(tc.err)
		if exitOf(err) != ExitUndetermined {
			t.Errorf("%s: exit %d, want %d", tc.name, exitOf(err), ExitUndetermined)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not say %q", tc.name, err, tc.want)
		}
		if tc.name == "too much data" && strings.Contains(err.Error(), "retry later") {
			t.Errorf("too much data: %q tells the caller to retry a read that cannot pass", err)
		}
	}
}

func TestRefusal(t *testing.T) {
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	quota := ceWith("resource_exhausted", "obs_query_quota", 429, "")
	quota.Details = []cloud.ErrorDetail{{Type: "controlplane.v1.QueryQuotaExhausted", Debug: json.RawMessage(`{"resetsAt":"2026-11-01T10:00:00Z"}`)}}
	throttled := ceWith("resource_exhausted", "rate_limited", 429, "")
	throttled.Header.Set("Retry-After", "30")
	for _, tc := range []struct {
		name string
		err  error
		code string
		at   time.Time
		ok   bool
	}{
		{"quota, mapped", MapCloudError(quota), ReasonQuotaExhausted, time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC), true},
		{"throttled", throttled, ReasonRateLimited, now.Add(30 * time.Second), true},
		{"in flight", ceWith("resource_exhausted", "in_flight_limit", 429, ""), ReasonRateLimited, time.Time{}, true},
		{"too much data never waits", ceWith("resource_exhausted", "", 429, "too much data"), ReasonTooMuchData, time.Time{}, true},
		{"not a refusal", ceWith("not_found", "", 404, ""), "", time.Time{}, false},
		{"not a cloud error", errors.New("boom"), "", time.Time{}, false},
	} {
		code, at, ok := Refusal(tc.err, now)
		if code != tc.code || !at.Equal(tc.at) || ok != tc.ok {
			t.Errorf("%s: Refusal = %q %v %v, want %q %v %v", tc.name, code, at, ok, tc.code, tc.at, tc.ok)
		}
	}
}
