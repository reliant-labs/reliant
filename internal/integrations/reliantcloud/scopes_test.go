// Copyright (c) 2025 Reliant Labs

package reliantcloud

import "testing"

func TestScopesReadEvents(t *testing.T) {
	for _, tc := range []struct {
		name           string
		scopes, events []string
		want           bool
	}{
		{"obs:read reads alerts and issues", []string{"vuln:read", "obs:read"}, []string{"alert.firing", "issue.new", "issue.*"}, true},
		{"events:read reads a feed family", []string{"events:read"}, []string{"alert.firing", "release.promoted", "test_run.recorded"}, true},
		{"a vuln:read token reads no alerts", []string{"vuln:read"}, []string{"alert.firing"}, false},
		{"one unreadable family is not reading every event", []string{"obs:read"}, []string{"alert.firing", "release.promoted"}, false},
		{"events:read never reads vulnerabilities", []string{"events:read"}, []string{"vulnerability.found"}, false},
		{"vuln:read reads the vulnerability feed", []string{"vuln:read"}, []string{"vulnerability.found"}, true},
		{"a wildcard of every type is not known to be read", []string{"events:read", "obs:read", "vuln:read"}, []string{"*"}, false},
		{"an unknown family", []string{"events:read"}, []string{"billing.charged"}, false},
		{"no events", []string{"obs:read"}, nil, false},
	} {
		if got := ScopesReadEvents(tc.scopes, tc.events); got != tc.want {
			t.Errorf("%s: ScopesReadEvents(%v, %v) = %v, want %v", tc.name, tc.scopes, tc.events, got, tc.want)
		}
	}
}
