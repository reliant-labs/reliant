// Package cli — `forge why --cloud`: the adoption ladder, what each rung a
// user climbs unlocks, read from the tiers in internal/benefits/benefits.yaml.
//
// WHY THIS EXISTS. After a deploy, the agent's user asks "what did I just
// get, and what would the next step add?". `forge why` answers "why forge at
// all"; this answers the ladder question with the same evidence discipline:
// a rung cites benefits, so what it says a rung gives is the registry's
// checked claims, and its status is theirs. docs/hosted/capability-tiers.md
// (the source for reliantlabs.io/cloud/what-you-get) is the same ladder,
// rendered; the cloud/what-you-get skill tells an agent when to quote it.
//
// The JSON document (forge.why.cloud/v1) is the interface for anything that
// renders the ladder elsewhere (deploy output, the console): it is built from
// the registry only, so it is the same in any directory.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/reliant-labs/forge/internal/benefits"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cliutil"
)

// whyCloudSchema names the `forge why --cloud --json` document.
const whyCloudSchema = "forge.why.cloud/v1"

// whyCloudReport is `forge why --cloud --json` (and the MCP why tool with
// cloud set).
type whyCloudReport struct {
	Schema string `json:"schema"`
	// Tiers is the whole ladder, rung 0 first.
	Tiers []whyCloudTier `json:"tiers"`
	// At is the rung the caller said the user is on (--at); absent when
	// none was given.
	At *int `json:"at,omitempty"`
	// Next is the rung after At; absent without --at and at the top.
	Next *whyCloudTier `json:"next,omitempty"`
	// Docs is the rendered ladder, relative to the forge repo root.
	Docs string `json:"docs"`
	// More is the command that lists every benefit.
	More string `json:"more"`
}

// whyCloudTier is one rung with its benefits expanded.
type whyCloudTier struct {
	Rung  int    `json:"rung"`
	ID    string `json:"id"`
	Title string `json:"title"`
	// Status is shipped, partial or coming, computed from the benefits.
	Status benefits.TierStatus `json:"status"`
	// Do is what the user does to reach the rung (markdown, one line).
	Do string `json:"do"`
	// Start is the first command, runnable as printed.
	Start string `json:"start"`
	// Skill is the command that prints the rung's playbook.
	Skill string `json:"skill"`
	// Get are the benefits the rung unlocks that ship; Coming the ones
	// still in progress (empty when none).
	Get    []whyBenefit `json:"get"`
	Coming []whyBenefit `json:"coming"`
}

// buildWhyCloudReport expands the ladder; at, when set, is a rung number or
// id and adds where the user is and what comes next.
func buildWhyCloudReport(reg *benefits.Registry, at string) (whyCloudReport, error) {
	name := cmdutil.Name()
	rep := whyCloudReport{
		Schema: whyCloudSchema,
		Tiers:  []whyCloudTier{},
		Docs:   benefits.TiersPath,
		More:   name + " project benefits --all",
	}
	for _, t := range reg.Tiers {
		rep.Tiers = append(rep.Tiers, expandTier(reg, t))
	}
	if at == "" {
		return rep, nil
	}
	t, ok := reg.Tier(at)
	if !ok {
		return whyCloudReport{}, cliutil.UserErr(name+" why --cloud --at "+at,
			fmt.Sprintf("no rung %q", at), "",
			"use a rung number or id: "+strings.Join(reg.TierKeys(), ", "))
	}
	rung := t.Rung
	rep.At = &rung
	if next, ok := reg.NextTier(t); ok {
		n := expandTier(reg, next)
		rep.Next = &n
	}
	return rep, nil
}

func expandTier(reg *benefits.Registry, t benefits.Tier) whyCloudTier {
	name := cmdutil.Name()
	out := whyCloudTier{
		Rung: t.Rung, ID: t.ID, Title: t.Title, Status: reg.TierStatus(t),
		Do:    oneLineText(t.Do),
		Start: name + " " + t.Start,
		Skill: name + " skill load " + t.Skill,
		Get:   []whyBenefit{}, Coming: []whyBenefit{},
	}
	shipped, coming := reg.TierBenefits(t)
	for _, b := range shipped {
		out.Get = append(out.Get, toWhyBenefit(b))
	}
	for _, b := range coming {
		out.Coming = append(out.Coming, toWhyBenefit(b))
	}
	return out
}

func toWhyBenefit(b benefits.Benefit) whyBenefit {
	return whyBenefit{
		ID: b.ID, Title: b.Title, Claim: oneLineText(b.Claim),
		Category: b.Category, Status: b.Status, Availability: b.Availability,
	}
}

func writeWhyCloudOutput(w io.Writer, rep whyCloudReport, jsonOut, verbose bool) error {
	if jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	return writeWhyCloud(w, rep, verbose)
}

// tierMark is the terminal's status mark.
var tierMark = map[benefits.TierStatus]string{
	benefits.TierShipped: "✅",
	benefits.TierPartial: "🟡",
	benefits.TierComing:  "🔜",
}

func writeWhyCloud(w io.Writer, rep whyCloudReport, verbose bool) error {
	var b strings.Builder
	name := cmdutil.Name()
	if rep.At == nil {
		b.WriteString("What you get on Reliant, rung by rung. Each rung is one thing you do and\n" +
			"what it unlocks; start at any rung and stop at any rung. A benefit tagged\n" +
			"[hosted] needs Reliant Cloud, [Reliant] the Reliant agent harness.\n\n")
		for _, t := range rep.Tiers {
			writeWhyCloudTier(&b, t, verbose)
		}
	} else {
		at := rep.Tiers[*rep.At]
		fmt.Fprintf(&b, "At rung %d (%s), the user has what every rung up to it unlocks:\n\n", at.Rung, at.Title)
		for _, t := range rep.Tiers[:*rep.At+1] {
			fmt.Fprintf(&b, "%d. %s %s\n", t.Rung, t.Title, tierMark[t.Status])
			b.WriteString(benefits.WrapText("Get: "+tierBenefitList(t.Get), whyWidth, "   "))
		}
		b.WriteString("\n")
		if rep.Next == nil {
			b.WriteString("That is the top rung: nothing further to climb.\n\n")
		} else {
			b.WriteString("Next rung:\n\n")
			writeWhyCloudTier(&b, *rep.Next, true)
		}
	}
	fmt.Fprintf(&b, "Each claim, checked: %s (`%s`). One rung: `%s why --cloud --at <rung>`.\n", rep.Docs, rep.More, name)
	_, err := io.WriteString(w, b.String())
	return err
}

func writeWhyCloudTier(b *strings.Builder, t whyCloudTier, verbose bool) {
	fmt.Fprintf(b, "%d. %s %s %s\n", t.Rung, t.Title, tierMark[t.Status], t.Status.Label())
	b.WriteString(benefits.WrapText("Do: "+t.Do, whyWidth, "   "))
	fmt.Fprintf(b, "   Start: %s\n", t.Start)
	if verbose {
		b.WriteString("   Get:\n")
		for _, e := range t.Get {
			b.WriteString("     - " + strings.TrimPrefix(benefits.WrapText(tierBenefitLine(e), whyWidth, "       "), "       "))
		}
		for _, e := range t.Coming {
			b.WriteString("     - (coming) " + strings.TrimPrefix(benefits.WrapText(tierBenefitLine(e), whyWidth, "       "), "       "))
		}
	} else {
		b.WriteString(benefits.WrapText("Get: "+tierBenefitList(t.Get), whyWidth, "   "))
		if len(t.Coming) > 0 {
			b.WriteString(benefits.WrapText("Coming: "+tierBenefitList(t.Coming), whyWidth, "   "))
		}
	}
	fmt.Fprintf(b, "   Playbook: %s\n\n", t.Skill)
}

// tierBenefitList is benefit titles, each tagged with what it needs beyond
// open-source forge.
func tierBenefitList(bs []whyBenefit) string {
	out := make([]string, len(bs))
	for i, e := range bs {
		out[i] = e.Title
		if tag := whyTag[e.Availability]; tag != "" {
			out[i] += " [" + tag + "]"
		}
	}
	return strings.Join(out, "; ")
}

func tierBenefitLine(e whyBenefit) string {
	line := e.Title
	if tag := whyTag[e.Availability]; tag != "" {
		line += " [" + tag + "]"
	}
	return line + ": " + e.Claim
}
