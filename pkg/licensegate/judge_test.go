package licensegate

import "testing"

// The judgement of one license expression, moved here from
// internal/securityreport with the judgement itself.

func TestLicenseDefaultPolicy(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want Action
	}{
		{"MIT", ""},
		{"Apache 2.0", ""}, // free text, not forbidden by name
		{"AGPL-3.0-or-later", ActionBlock},
		{"GPL-2.0-only", ActionWarn},
		{"MIT OR GPL-3.0-only", ""}, // choose MIT
		{"MIT AND LGPL-2.1", ActionWarn},
		{"(MIT OR AGPL-3.0) AND BSD-3-Clause", ""},
		{"GPL-2.0 WITH Classpath-exception-2.0", ActionWarn},
	} {
		if got, _ := judgeLicense(tc.expr, nil, nil); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.expr, got, tc.want)
		}
	}
}

func TestLicenseCombinedAllowDenyChoices(t *testing.T) {
	allowed, denied := licenseSet("MIT"), licenseSet("MIT")
	if got, _ := judgeLicense("MIT OR AGPL-3.0", allowed, denied); got != ActionBlock {
		t.Fatalf("disjoint choices passed: %q", got)
	}
	if got, _ := judgeLicense("MIT OR AGPL-3.0 OR Apache-2.0", licenseSet("AGPL-3.0", "Apache-2.0"), denied); got != "" {
		t.Fatalf("acceptable choice refused: %q", got)
	}
}

func TestLicenseDenylist(t *testing.T) {
	denied := map[string]bool{"agpl-3.0": true}
	for _, tc := range []struct {
		expr string
		want Action
	}{
		{"AGPL-3.0-only", ActionBlock},
		{"MIT OR AGPL-3.0", ""},
		{"GPL-2.0", ""}, // a deny list replaces the default categories
	} {
		if got, _ := judgeLicense(tc.expr, nil, denied); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.expr, got, tc.want)
		}
	}
	// deny wins over allow.
	if got, _ := judgeLicense("AGPL-3.0", map[string]bool{"agpl-3.0": true, "mit": true}, denied); got != ActionBlock {
		t.Errorf("an allowed and denied license: %q", got)
	}
}
