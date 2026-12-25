package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/benefits"
)

// The ladder report carries every rung in order, each benefit expanded and
// split by whether it ships, and --at adds where the user is and the next
// rung.
func TestBuildWhyCloudReport(t *testing.T) {
	reg, err := benefits.Load()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := buildWhyCloudReport(reg, "")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Schema != whyCloudSchema || len(rep.Tiers) != len(reg.Tiers) || rep.At != nil || rep.Next != nil {
		t.Fatalf("schema %q, %d tiers, at %v, next %v; want %q, %d, none, none", rep.Schema, len(rep.Tiers), rep.At, rep.Next, whyCloudSchema, len(reg.Tiers))
	}
	for i, tr := range rep.Tiers {
		src := reg.Tiers[i]
		if tr.Rung != i || tr.ID != src.ID || len(tr.Get)+len(tr.Coming) != len(src.Benefits) {
			t.Errorf("rung %d: got %+v", i, tr)
		}
		if tr.Start != Name()+" "+src.Start || tr.Skill != Name()+" skill load "+src.Skill {
			t.Errorf("rung %d: start %q, skill %q; want full commands", i, tr.Start, tr.Skill)
		}
		for _, b := range tr.Get {
			if b.Status == benefits.StatusInProgress || b.Claim == "" {
				t.Errorf("rung %d: get holds %+v", i, b)
			}
		}
		for _, b := range tr.Coming {
			if b.Status != benefits.StatusInProgress {
				t.Errorf("rung %d: coming holds shipped %q", i, b.ID)
			}
		}
	}

	byID, err := buildWhyCloudReport(reg, "host")
	if err != nil {
		t.Fatal(err)
	}
	host, _ := reg.Tier("host")
	if byID.At == nil || *byID.At != host.Rung || byID.Next == nil || byID.Next.Rung != host.Rung+1 {
		t.Errorf("--at host: at %v, next %+v; want %d and the rung after", byID.At, byID.Next, host.Rung)
	}
	top := fmt.Sprint(len(reg.Tiers) - 1)
	atTop, err := buildWhyCloudReport(reg, top)
	if err != nil || atTop.Next != nil {
		t.Errorf("--at %s (the top): next %+v, err %v; want no next", top, atTop.Next, err)
	}
	if _, err := buildWhyCloudReport(reg, "no-such-rung"); err == nil || !strings.Contains(err.Error(), "0 ("+reg.Tiers[0].ID+")") {
		t.Errorf("an unknown rung: err = %v, want one listing the rungs", err)
	}
}

// `forge why --cloud` works with no forge.yaml; --at prints what the user
// has and the next rung in full; --json is forge.why.cloud/v1; --at needs
// --cloud, and --cloud takes no reason.
func TestWhyCloudCmd(t *testing.T) {
	reg, err := benefits.Load()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	all, err := runWhyRoot(t, dir, "why", "--cloud")
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range reg.Tiers {
		if !strings.Contains(all, fmt.Sprintf("%d. %s", tr.Rung, tr.Title)) || !strings.Contains(all, "Start: "+Name()+" "+tr.Start) {
			t.Errorf("`why --cloud` lacks rung %d (%s):\n%s", tr.Rung, tr.ID, all)
		}
	}

	at, err := runWhyRoot(t, dir, "why", "--cloud", "--at", "1")
	if err != nil {
		t.Fatal(err)
	}
	next := reg.Tiers[2]
	if !strings.Contains(at, "At rung 1 ("+reg.Tiers[1].Title+")") || !strings.Contains(at, "Next rung:") || !strings.Contains(at, "Start: "+Name()+" "+next.Start) {
		t.Errorf("`why --cloud --at 1` should say where the user is and print rung 2 in full:\n%s", at)
	}
	if strings.Contains(at, fmt.Sprintf("%d. %s", reg.Tiers[3].Rung, reg.Tiers[3].Title)) {
		t.Errorf("`why --cloud --at 1` prints rung 3; only the next rung belongs there:\n%s", at)
	}
	for _, line := range strings.Split(all+at, "\n") {
		// Prose wraps; a command (Start, Playbook) is printed whole so it
		// can be pasted.
		command := strings.HasPrefix(strings.TrimSpace(line), "Start: ") || strings.HasPrefix(strings.TrimSpace(line), "Playbook: ")
		if !command && strings.HasPrefix(line, "   ") && len([]rune(line)) > whyWidth && strings.Contains(strings.TrimSpace(line), " ") {
			t.Errorf("line over %d columns: %q", whyWidth, line)
		}
	}

	raw, err := runWhyRoot(t, dir, "why", "--cloud", "--at", "host", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema string `json:"schema"`
		At     *int   `json:"at"`
		Next   *struct {
			ID string `json:"id"`
		} `json:"next"`
		Tiers []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Get    []struct {
				ID string `json:"id"`
			} `json:"get"`
		} `json:"tiers"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("--json is not JSON: %v\n%s", err, raw)
	}
	host, _ := reg.Tier("host")
	if doc.Schema != whyCloudSchema || doc.At == nil || *doc.At != host.Rung || doc.Next == nil || doc.Next.ID != reg.Tiers[host.Rung+1].ID || len(doc.Tiers) != len(reg.Tiers) {
		t.Errorf("--json document = %s", raw)
	}

	if _, err := runWhyRoot(t, dir, "why", "--at", "1"); err == nil || !strings.Contains(err.Error(), "--cloud") {
		t.Errorf("--at without --cloud: err = %v, want one naming --cloud", err)
	}
	if _, err := runWhyRoot(t, dir, "why", "--cloud", reg.Reasons[0].ID); err == nil || !strings.Contains(err.Error(), "--at") {
		t.Errorf("--cloud with a reason: err = %v, want one naming --at", err)
	}
}

// adopt/any-stack walks the ladder rung by rung and cloud/what-you-get maps
// commands to rungs, both by hand-written tables: each must name every rung
// as the registry numbers and titles it, so the two skills and the tier page
// cannot describe two ladders.
func TestAdoptLadderMatchesTiers(t *testing.T) {
	reg, err := benefits.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range []string{"adopt/any-stack", "cloud/what-you-get"} {
		body, err := loadForgeShippedSkill(skill)
		if err != nil {
			t.Fatalf("%s: %v", skill, err)
		}
		for _, tr := range reg.Tiers {
			if want := fmt.Sprintf("%d %s", tr.Rung, tr.Title); !strings.Contains(string(body), want) {
				t.Errorf("skill %s does not name rung %q as the registry does (internal/benefits/benefits.yaml tiers)", skill, want)
			}
		}
		if extra := fmt.Sprintf("| **%d ", len(reg.Tiers)); strings.Contains(string(body), extra) {
			t.Errorf("skill %s names a rung %d; the registry's ladder ends at %d", skill, len(reg.Tiers), len(reg.Tiers)-1)
		}
	}
}
