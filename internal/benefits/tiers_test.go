package benefits

import (
	"strings"
	"testing"
)

// tiersRegistry is a minimal valid registry plus the tiers given, for the
// validation cases below.
func tiersRegistry(tiers string) string {
	return validCategories + "benefits:\n" +
		"  - {id: a, category: build, title: A, claim: C, availability: forge, evidence: [{path: go.mod}]}\n" +
		"  - {id: b, category: build, title: B, claim: C, availability: hosted, evidence: [{path: go.mod}]}\n" +
		"  - {id: soon, category: build, title: Soon, claim: C, status: in-progress, availability: hosted, evidence: [{path: go.mod}]}\n" +
		tiers
}

func TestValidateTiers(t *testing.T) {
	tier := func(rung, id, benefits string) string {
		return "  - {rung: " + rung + ", id: " + id + ", title: T, do: D, start: obs init prod, skill: adopt, benefits: [" + benefits + "]}\n"
	}
	for _, tc := range []struct {
		name, tiers, wantErr string
	}{
		{name: "valid", tiers: "tiers:\n" + tier("0", "observe", "a") + tier("1", "host", "b, soon")},
		{name: "rungs out of order", tiers: "tiers:\n" + tier("1", "observe", "a"),
			wantErr: `tiers[0] "observe": rung 1; rungs are 0, 1, 2 … in order, so this one is 0`},
		{name: "unknown benefit", tiers: "tiers:\n" + tier("0", "observe", "nope"),
			wantErr: `tiers[0] "observe": benefit "nope" is not a benefits[].id`},
		{name: "a benefit on two rungs", tiers: "tiers:\n" + tier("0", "observe", "a") + tier("1", "host", "a"),
			wantErr: `tiers[1] "host": benefit "a" is already unlocked by tier "observe"; a benefit belongs to one rung`},
		{name: "duplicate id", tiers: "tiers:\n" + tier("0", "observe", "a") + tier("1", "observe", "b"),
			wantErr: `tiers[1] "observe": duplicate tier id`},
		{name: "numeric id", tiers: "tiers:\n" + tier("0", "4", "a"),
			wantErr: `id may not be a number`},
		{name: "no benefits", tiers: "tiers:\n" + tier("0", "observe", ""),
			wantErr: `tiers[0] "observe": benefits is empty`},
		{name: "forge in start", tiers: "tiers:\n  - {rung: 0, id: observe, title: T, do: D, start: forge obs init, skill: adopt, benefits: [a]}\n",
			wantErr: `write the path under the root, without the leading`},
		{name: "pipe in do", tiers: "tiers:\n  - {rung: 0, id: observe, title: T, do: 'a | b', start: obs init, skill: adopt, benefits: [a]}\n",
			wantErr: `may not contain '|'`},
		{name: "long title", tiers: "tiers:\n  - {rung: 0, id: observe, title: one two three four five, do: D, start: obs init, skill: adopt, benefits: [a]}\n",
			wantErr: `title has 5 words; at most 4`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tiersRegistry(tc.tiers)))
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("Parse: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("Parse error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

// A rung's status is its benefits', never a word typed into the YAML: it
// flips the day a cited benefit ships.
func TestTierStatusFollowsTheBenefits(t *testing.T) {
	r, err := Parse([]byte(tiersRegistry("tiers:\n" +
		"  - {rung: 0, id: shipped, title: T, do: D, start: obs init, skill: adopt, benefits: [a, b]}\n" +
		"  - {rung: 1, id: coming, title: T, do: D, start: obs init, skill: adopt, benefits: [soon]}\n")))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.TierStatus(r.Tiers[0]); got != TierShipped {
		t.Errorf("rung 0 = %s, want shipped", got)
	}
	if got := r.TierStatus(r.Tiers[1]); got != TierComing {
		t.Errorf("rung 1 = %s, want coming", got)
	}
	partial := Tier{Benefits: []string{"a", "soon"}}
	if got := r.TierStatus(partial); got != TierPartial {
		t.Errorf("a mixed rung = %s, want partial", got)
	}
	shipped, coming := r.TierBenefits(partial)
	if len(shipped) != 1 || shipped[0].ID != "a" || len(coming) != 1 || coming[0].ID != "soon" {
		t.Errorf("TierBenefits = %v / %v, want [a] / [soon]", shipped, coming)
	}
	table := RenderTiersTable(r, true)
	for _, want := range []string{"| 0. T ", "[A](../benefits.md#a), [B](../benefits.md#b) _(hosted)_", "coming: [Soon](../benefits.md#soon) _(hosted)_", "| Coming "} {
		if !strings.Contains(table, want) {
			t.Errorf("table is missing %q:\n%s", want, table)
		}
	}
}

func TestTierLookup(t *testing.T) {
	r, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Tiers) == 0 {
		t.Fatal("benefits.yaml declares no tiers")
	}
	byNumber, ok := r.Tier("0")
	if !ok || byNumber.Rung != 0 {
		t.Fatalf("Tier(\"0\") = %+v, %v", byNumber, ok)
	}
	byID, ok := r.Tier(byNumber.ID)
	if !ok || byID.Rung != 0 {
		t.Fatalf("Tier(%q) = %+v, %v", byNumber.ID, byID, ok)
	}
	if _, ok := r.Tier("99"); ok {
		t.Error("Tier(\"99\") found a rung")
	}
	top := r.Tiers[len(r.Tiers)-1]
	if _, ok := r.NextTier(top); ok {
		t.Error("NextTier of the top rung found one")
	}
	if next, ok := r.NextTier(byNumber); !ok || next.Rung != 1 {
		t.Errorf("NextTier(0) = %+v, %v; want rung 1", next, ok)
	}
}

// The shipped ladder: adopt/any-stack's rungs (observe, record and secure,
// gate and drive, host, grow beside, native), in that order, each
// unlocking at least one benefit that ships: the page offers a rung only for
// what a reader can use today.
func TestShippedLadder(t *testing.T) {
	r, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, tr := range r.Tiers {
		ids = append(ids, tr.ID)
	}
	if got, want := strings.Join(ids, " "), "observe record gate-and-drive host grow-beside native"; got != want {
		t.Errorf("rungs = %s, want %s", got, want)
	}
	for _, tr := range r.Tiers {
		shipped, _ := r.TierBenefits(tr)
		if len(shipped) == 0 {
			t.Errorf("rung %d (%s) unlocks nothing that ships; a rung on the page needs at least one shipped benefit", tr.Rung, tr.ID)
		}
	}
}
