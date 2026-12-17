// Copyright (c) 2026 Reliant Labs

package cputier

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string // Weights.String(); "" for nil
		err  string
	}{
		{in: "", want: ""},
		{in: "  off ", want: ""},
		{in: "OFF", want: ""},
		{in: "on", want: "release=10000,gate=2500,pr=600,automation=200,chat=100,default=100"},
		{in: "release=10000,gate=2500,pr=600,automation=200,chat=100", want: "release=10000,gate=2500,pr=600,automation=200,chat=100,default=100"},
		{in: " gate = 2500 , ", want: "gate=2500,default=100"},
		{in: "gate=2500,default=50", want: "gate=2500,default=50"},
		{in: "nightly-bench=300", want: "nightly-bench=300,default=100"},
		{in: "gate", err: "is not <tier>=<weight>"},
		{in: "gate=0", err: "from 1 to 10000"},
		{in: "gate=10001", err: "from 1 to 10000"},
		{in: "gate=high", err: "from 1 to 10000"},
		{in: "gate=1,gate=2", err: "set twice"},
		{in: "Gate=1", err: "lowercase"},
		{in: "cmd-1-2=5", err: "may not start with cmd-"},
		{in: "../x=5", err: "lowercase"},
		{in: ",", err: "sets no tier"},
	} {
		got, err := Parse(c.in)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("Parse(%q) error = %v, want one containing %q", c.in, err, c.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("Parse(%q): %v", c.in, err)
			continue
		}
		if (got == nil) != (c.want == "") || got.String() != c.want {
			t.Errorf("Parse(%q) = %v (%q), want %q", c.in, got, got.String(), c.want)
		}
	}
}

// "on" hands out a copy: a caller changing it never changes the next one's.
func TestParseOnIsACopy(t *testing.T) {
	w, _ := Parse("on")
	w[Gate] = 1
	if Recommended[Gate] != 2500 {
		t.Fatalf("Parse(on) aliased Recommended: gate is now %d", Recommended[Gate])
	}
}

func TestResolve(t *testing.T) {
	w := Weights{Gate: 2500, Default: 100}
	for tier, want := range map[string]string{Gate: Gate, PR: Default, "": Default, "unknown": Default, Default: Default} {
		if got := w.Resolve(tier); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", tier, got, want)
		}
	}
	var none Weights
	if got := none.Resolve(Gate); got != Default {
		t.Errorf("nil Weights Resolve(gate) = %q, want default", got)
	}
}

func TestForRun(t *testing.T) {
	for _, c := range []struct {
		declared    string
		interactive bool
		want        string
	}{
		{"", true, Chat},
		{"", false, Automation},
		{Gate, true, Gate},
		{Release, false, Release},
	} {
		if got := ForRun(c.declared, c.interactive); got != c.want {
			t.Errorf("ForRun(%q, %v) = %q, want %q", c.declared, c.interactive, got, c.want)
		}
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range append([]string{"a", "nightly_bench", "x-1", strings.Repeat("a", 32)}, WellKnown...) {
		if err := ValidName(ok); err != nil {
			t.Errorf("ValidName(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "1st", "-x", "Gate", "a/b", "a.b", "cmd-1", strings.Repeat("a", 33)} {
		if ValidName(bad) == nil {
			t.Errorf("ValidName(%q) = nil, want an error", bad)
		}
	}
}
