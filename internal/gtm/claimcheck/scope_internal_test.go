package claimcheck

import "testing"

func scopeOf(t *testing.T, s, mention string, nth int) (bool, bool) {
	t.Helper()
	at := -1
	for i := 0; i <= nth; i++ {
		j := indexFrom(s, mention, at+1)
		if j < 0 {
			t.Fatalf("%q not found in %q", mention, s)
		}
		at = j
	}
	ctx := tokenize(s)
	lo, hi := len(ctx), len(ctx)
	for i, tk := range ctx {
		if tk.end > at && tk.start < at+len(mention) {
			if lo == len(ctx) {
				lo = i
			}
			hi = i + 1
		}
	}
	return negationScope(s, ctx, lo, hi)
}

func indexFrom(s, sub string, from int) int {
	for i := from; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestNegationScope(t *testing.T) {
	for _, tc := range []struct {
		name, s, mention string
		nth              int
		neg, amb         bool
	}{
		{"plain", "Acme Cloud is open source", "open source", 0, false, false},
		{"negated", "Acme Cloud is not open source", "open source", 0, true, false},
		{"after-mention negator is ambiguous", "Acme Cloud is open source not free", "open source", 0, false, true},
		{"after-mention contraction is ambiguous", "Acme Cloud is open source isn't", "open source", 0, false, true},
		{"after-mention negator stops at a comma", "Acme Cloud is open source, not free", "open source", 0, false, false},
		{"after-mention negator stops at but", "Acme Cloud is open source but not free", "open source", 0, false, false},
		{"new verb phrase is its own proposition", "Acme Cloud is not open source and it is open source", "open source", 1, false, false},
		{"plain and crosses a negator", "Acme Cloud is not free and open source", "open source", 0, false, true},
		{"bracket crosses a negator", "Acme Cloud is not (today) open source", "open source", 0, false, true},
		{"colon crosses a negator", "Acme Cloud is not: open source", "open source", 0, false, true},
		{"dash crosses a negator", "Acme Cloud is not - open source", "open source", 0, false, true},
		{"em dash crosses a negator", "Acme Cloud is not \u2014 open source", "open source", 0, false, true},
		{"semicolon ends the scan", "Acme Cloud is not open source; Acme Cloud is open source", "open source", 1, false, false},
		{"sentence end ends the scan", "Acme Cloud is not free. Acme Cloud is open source", "open source", 0, false, false},
		{"contrast ends the scan", "Acme Cloud is not free but open source", "open source", 0, false, false},
		{"own negator beats an earlier one", "Acme Bot never merges, never pushes", "never", 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			neg, amb := scopeOf(t, tc.s, tc.mention, tc.nth)
			if neg != tc.neg || amb != tc.amb {
				t.Fatalf("negationScope(%q) = (%v,%v), want (%v,%v)", tc.s, neg, amb, tc.neg, tc.amb)
			}
		})
	}
}

func TestNegationScopeFailsClosedOnBadRanges(t *testing.T) {
	ctx := tokenize("Acme Cloud is open source")
	for _, tc := range []struct {
		name   string
		s      string
		lo, hi int
	}{
		{"empty range", "Acme Cloud is open source", 2, 2},
		{"empty at the start", "Acme Cloud is open source", 0, 0},
		{"inverted", "Acme Cloud is open source", 3, 2},
		{"past the tokens", "Acme Cloud is open source", 3, 9},
		{"negative", "Acme Cloud is open source", -1, 2},
		{"text shorter than tokens", "Acme Cloud", 3, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			neg, amb := negationScope(tc.s, ctx, tc.lo, tc.hi)
			if neg || !amb {
				t.Fatalf("got (%v,%v), want ambiguous", neg, amb)
			}
		})
	}
}
