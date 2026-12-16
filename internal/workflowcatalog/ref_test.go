// Copyright (c) 2025 Reliant Labs

package workflowcatalog

import "testing"

func TestParseRef(t *testing.T) {
	cases := []struct {
		in   string
		want Ref
		err  bool
	}{
		{in: "triage", want: Ref{Name: "triage"}},
		{in: "triage@v3", want: Ref{Name: "triage", Version: 3}},
		{in: "triage@3", want: Ref{Name: "triage", Version: 3}},
		{in: "triage@prod", want: Ref{Name: "triage", Label: "prod"}},
		{in: "triage@latest", want: Ref{Name: "triage"}},
		{in: " triage ", want: Ref{Name: "triage"}},
		{in: "", err: true},
		{in: "Triage", err: true},
		{in: "a/triage", err: true},
		{in: "triage@", err: true},
		{in: "triage@v0", err: true},
		{in: "triage@Prod", err: true},
		{in: "triage@v-1", err: true},
		{in: "builtin://agent", err: true},
	}
	for _, c := range cases {
		got, err := ParseRef(c.in)
		if c.err {
			if err == nil {
				t.Errorf("ParseRef(%q) = %+v, want an error", c.in, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("ParseRef(%q) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
}

func TestValidateLabel(t *testing.T) {
	for _, ok := range []string{"prod", "staging-2", "canary.eu", "a_b"} {
		if err := ValidateLabel(ok); err != nil {
			t.Errorf("ValidateLabel(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "latest", "v3", "3", "Prod", "-x", "has space"} {
		if err := ValidateLabel(bad); err == nil {
			t.Errorf("ValidateLabel(%q) accepted it", bad)
		}
	}
}

func TestRefString(t *testing.T) {
	for in, want := range map[string]string{"triage": "triage", "triage@3": "triage@v3", "triage@prod": "triage@prod"} {
		r, err := ParseRef(in)
		if err != nil || r.String() != want {
			t.Errorf("ParseRef(%q).String() = %q, %v; want %q", in, r.String(), err, want)
		}
	}
}
