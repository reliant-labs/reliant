package benefits

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// WHY TIERS EXIST. Reliant meets an app where it is: most apps already run
// on Vercel, Supabase, Fly or the App Store, and the first thing forge gives
// them needs no rewrite. The question an agent's user asks after each step is
// "what did I just get, and what does the next step add?". The ladder answers
// it once, as data: each rung is one thing the user does and the benefits it
// unlocks, cited by id. A rung states no claim of its own, so what the
// /cloud/what-you-get page, `forge why --cloud` and the skills say a rung
// gives is exactly the registry's evidence-checked claims, and a rung's
// status follows its benefits' statuses instead of a plan.
//
// Validate holds the ladder to that:
//
//   - rungs are 0, 1, 2 … in order, each with a unique kebab-case id;
//   - every cited id is a benefit, cited once in the whole ladder (a benefit
//     is unlocked at one rung);
//   - the start command and the skill are well-formed (internal/cli resolves
//     them against the real command tree and the shipped skills).

// Tier is one rung of the adoption ladder.
type Tier struct {
	// Rung is its position, from 0.
	Rung int `yaml:"rung" json:"rung"`
	// ID is kebab-case and unique: the docs/hosted/capability-tiers.md
	// anchor and the `forge why --cloud --at` argument.
	ID string `yaml:"id" json:"id"`
	// Title is at most four words.
	Title string `yaml:"title" json:"title"`
	// Do is what the user does to reach the rung, one sentence of
	// markdown; it is a table cell.
	Do string `yaml:"do" json:"do"`
	// Start is the first command, a path under the `forge` root with its
	// arguments ("obs init prod").
	Start string `yaml:"start" json:"start"`
	// Skill is the playbook for the rung.
	Skill string `yaml:"skill" json:"skill"`
	// Benefits are the ids of the entries the rung unlocks.
	Benefits []string `yaml:"benefits" json:"benefits"`
}

// TierStatus is how much of a rung ships, computed from the statuses of the
// benefits it cites (Registry.TierStatus).
type TierStatus string

const (
	// TierShipped means every benefit the rung cites ships.
	TierShipped TierStatus = "shipped"
	// TierPartial means some ship and some are in-progress.
	TierPartial TierStatus = "partial"
	// TierComing means none ships yet.
	TierComing TierStatus = "coming"
)

// tierStatusLabel is the word the page's table prints. No emoji: prettier
// counts one as two columns, so a table holding one could never be
// prettier-canonical (render.go). The terminal output adds its own.
var tierStatusLabel = map[TierStatus]string{
	TierShipped: "Shipped",
	TierPartial: "Partly shipped",
	TierComing:  "Coming",
}

// Label is the status as the page and the terminal word it.
func (s TierStatus) Label() string { return tierStatusLabel[s] }

// Length bounds, in bytes after collapsing whitespace.
const (
	maxTierTitleWords = 4
	maxTierDoLen      = 320
)

// reservedTierAnchors are docs/hosted/capability-tiers.md's own headings.
var reservedTierAnchors = map[string]bool{"contents": true, "how-this-page-stays-true": true}

func (r *Registry) validateTiers(fail func(format string, args ...any)) {
	byID := map[string]bool{}
	for _, b := range r.Benefits {
		byID[b.ID] = true
	}
	seen := map[string]bool{}
	citedBy := map[string]string{}
	for i, t := range r.Tiers {
		where := fmt.Sprintf("tiers[%d] %q", i, t.ID)
		if t.Rung != i {
			fail("%s: rung %d; rungs are 0, 1, 2 … in order, so this one is %d", where, t.Rung, i)
		}
		switch {
		case !kebabID.MatchString(t.ID):
			fail("%s: id must be kebab-case", where)
		case seen[t.ID]:
			fail("%s: duplicate tier id", where)
		case reservedTierAnchors[t.ID]:
			fail("%s: id %q is reserved for a capability-tiers.md heading", where, t.ID)
		case isRungNumber(t.ID):
			fail("%s: id may not be a number (`forge why --cloud --at` reads a number as a rung)", where)
		}
		seen[t.ID] = true
		if strings.TrimSpace(t.Title) == "" {
			fail("%s: title is empty", where)
		} else if n := len(strings.Fields(t.Title)); n > maxTierTitleWords {
			fail("%s: title has %d words; at most %d", where, n, maxTierTitleWords)
		}
		validateProse(where, "do", t.Do, maxTierDoLen, fail)
		if strings.ContainsAny(t.Title+t.Do, "|") {
			fail("%s: title and do may not contain '|' (they are table cells)", where)
		}
		if t.Start == "" {
			fail("%s: start is empty; name the first command", where)
		} else if msg := validateEvidence(Evidence{Command: t.Start}); msg != "" {
			fail("%s: start: %s", where, msg)
		}
		if t.Skill == "" {
			fail("%s: skill is empty; name the rung's playbook", where)
		} else if msg := validateEvidence(Evidence{Skill: t.Skill}); msg != "" {
			fail("%s: skill: %s", where, msg)
		}
		if len(t.Benefits) == 0 {
			fail("%s: benefits is empty; name what the rung unlocks", where)
		}
		for _, id := range t.Benefits {
			switch owner, dup := citedBy[id]; {
			case !byID[id]:
				fail("%s: benefit %q is not a benefits[].id", where, id)
			case dup && owner == t.ID:
				fail("%s: benefit %q is cited twice", where, id)
			case dup:
				fail("%s: benefit %q is already unlocked by tier %q; a benefit belongs to one rung", where, id, owner)
			}
			citedBy[id] = t.ID
		}
	}
}

func isRungNumber(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

// TierStatus computes how much of t ships from the benefits it cites.
func (r *Registry) TierStatus(t Tier) TierStatus {
	shipped, coming := r.TierBenefits(t)
	switch {
	case len(coming) == 0:
		return TierShipped
	case len(shipped) == 0:
		return TierComing
	}
	return TierPartial
}

// TierBenefits splits the benefits t cites into what ships and what is
// in-progress, each in the order the rung cites them.
func (r *Registry) TierBenefits(t Tier) (shipped, coming []Benefit) {
	for _, id := range t.Benefits {
		b, ok := r.Benefit(id)
		if !ok {
			continue // Validate refuses it; nothing to render
		}
		if b.Status == StatusInProgress {
			coming = append(coming, b)
			continue
		}
		shipped = append(shipped, b)
	}
	return shipped, coming
}

// Tier finds a rung by its number ("4") or its id ("host").
func (r *Registry) Tier(key string) (Tier, bool) {
	key = strings.TrimSpace(key)
	if n, err := strconv.Atoi(key); err == nil {
		if n >= 0 && n < len(r.Tiers) {
			return r.Tiers[n], true
		}
		return Tier{}, false
	}
	for _, t := range r.Tiers {
		if t.ID == key {
			return t, true
		}
	}
	return Tier{}, false
}

// NextTier is the rung after t; false at the top of the ladder.
func (r *Registry) NextTier(t Tier) (Tier, bool) {
	if t.Rung+1 < len(r.Tiers) {
		return r.Tiers[t.Rung+1], true
	}
	return Tier{}, false
}

// TierKeys lists every rung as "<rung>|<id>", for an error naming the
// choices.
func (r *Registry) TierKeys() []string {
	out := make([]string, len(r.Tiers))
	for i, t := range r.Tiers {
		out[i] = strconv.Itoa(t.Rung) + " (" + t.ID + ")"
	}
	return out
}

// TiersPath is the rendered ladder, relative to the repo root: the source
// for reliantlabs.io/cloud/what-you-get.
const TiersPath = "docs/hosted/capability-tiers.md"

// tierBenefitsLink is a benefit's anchor as seen from TiersPath.
const tierBenefitsLink = "../benefits.md"

// RenderTiersTable renders the ladder as one markdown table (rung, what you
// do, what you get, status). link points each benefit at its
// docs/benefits.md entry, relative to TiersPath; a skill renders it without.
func RenderTiersTable(r *Registry, link bool) string {
	rows := [][]string{{"Rung", "What you do", "What you get", "Status"}}
	for _, t := range r.Tiers {
		shipped, coming := r.TierBenefits(t)
		var got []string
		for _, b := range shipped {
			got = append(got, tierBenefitCell(b, link))
		}
		cell := strings.Join(got, ", ")
		if len(coming) > 0 {
			var next []string
			for _, b := range coming {
				next = append(next, tierBenefitCell(b, link))
			}
			if cell != "" {
				cell += "; "
			}
			cell += "coming: " + strings.Join(next, ", ")
		}
		rows = append(rows, []string{fmt.Sprintf("%d. %s", t.Rung, t.Title), oneLine(t.Do), cell, r.TierStatus(t).Label()})
	}
	var buf bytes.Buffer
	writeTable(&buf, rows)
	return buf.String()
}

func tierBenefitCell(b Benefit, link bool) string {
	s := b.Title
	if link {
		s = fmt.Sprintf("[%s](%s#%s)", b.Title, tierBenefitsLink, b.ID)
	}
	if tag := readmeTag[b.Availability]; tag != "" {
		s += " " + tag
	}
	return s
}

// RenderTiers renders the whole of docs/hosted/capability-tiers.md.
func RenderTiers(r *Registry) []byte {
	var buf bytes.Buffer
	p := func(format string, args ...any) { fmt.Fprintf(&buf, format, args...) }

	p("<!-- Generated from internal/benefits/benefits.yaml (tiers) by `task docs:benefits`; edit the YAML, not this file.\n\n" +
		"The source for reliantlabs.io/cloud/what-you-get. A rung states no claim of\n" +
		"its own: it cites benefits, and its status is computed from theirs.\n" +
		"-->\n\n")
	p("# What you get on Reliant, rung by rung\n\n")
	p("Reliant meets an app where it is. Each rung below is one thing you do and\n" +
		"what it unlocks, from monitoring an app forge never built to a project\n" +
		"forge generates. Start at any rung that helps and stop at any rung:\n" +
		"nothing above it is required, and nothing below it is taken away.\n" +
		"`forge why --cloud` prints the same ladder in a terminal.\n\n")
	p("<a id=\"how-this-page-stays-true\"></a>\n\n")
	p("**How this page stays true.** Every item under \"What you get\" is an entry\n"+
		"in [benefits.md](%s), where a test resolves its evidence\n"+
		"against the forge binary and this repository. A rung is _Shipped_ when\n"+
		"everything it cites ships, _Partly shipped_ when some of it is still in\n"+
		"progress, and _Coming_ when none of it ships yet: these words follow the\n"+
		"registry, never a plan. This page renders the registry of the forge source\n"+
		"it was built from, and a released forge can lag it: `forge why --cloud` on\n"+
		"the binary you run is authoritative for that binary. _(hosted)_ marks a\n"+
		"benefit that needs Reliant Cloud, _(Reliant)_ one that needs the Reliant\n"+
		"agent harness.\n\n", tierBenefitsLink)
	p("%s\n", RenderTiersTable(r, true))
	for _, t := range r.Tiers {
		shipped, coming := r.TierBenefits(t)
		p("---\n\n")
		p("<a id=\"%s\"></a>\n\n", t.ID)
		p("## %d. %s\n\n", t.Rung, t.Title)
		p("%s\n\n", withStop(oneLine(t.Do)))
		p("**Start:** `forge %s` · **Playbook:** `forge skill load %s` · **Status:** %s\n\n", t.Start, t.Skill, r.TierStatus(t).Label())
		if len(shipped) > 0 {
			p("**What you get:**\n\n")
			for _, b := range shipped {
				p("- %s: %s\n", tierBenefitCell(b, true), withStop(oneLine(b.Claim)))
			}
			p("\n")
		}
		if len(coming) > 0 {
			p("**Coming (in progress, not shipped):**\n\n")
			for _, b := range coming {
				p("- %s: %s\n", tierBenefitCell(b, true), withStop(oneLine(b.Claim)))
			}
			p("\n")
		}
	}
	return append(bytes.TrimRight(buf.Bytes(), "\n"), '\n')
}
