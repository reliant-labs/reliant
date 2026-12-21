package licensegate

import (
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// Artifact is one artifact a release ships, as the gate judges it: the
// packages its SBOM names, or why they could not be read.
type Artifact struct {
	Name string
	// Components are the packages its SBOM names. Read only when
	// Unscanned is "".
	Components []Component
	// Unscanned, when not "", says why the artifact's licenses could not
	// be read ("no SBOM", "skipped: --no-sbom", "its SBOM is not in this
	// ledger: ..."). An unscanned artifact is never a pass: enforce
	// refuses it (release.RefusalLicenseGateUnscanned).
	Unscanned string
}

// Evaluation is an env's license gate over the artifacts a release ships.
// Each list entry names its artifact, so the record and the refusal say
// where a package is.
type Evaluation struct {
	// Mode is the gate's mode, as declared.
	Mode release.DeliveryMode
	// Artifacts is how many artifacts were judged.
	Artifacts int
	// Blocking are the packages under a license the gate refuses:
	// "<artifact>: <package> <version> (<license>)".
	Blocking []string
	// Warning are the packages under a license the gate warns on, in the
	// same form.
	Warning []string
	// Unscanned are the artifacts whose licenses could not be read:
	// "<artifact> (<why>)".
	Unscanned []string
	// Notes are each SBOM's judgement notes (expired exceptions).
	Notes []string
	// Unknown counts the packages whose SBOM records no license.
	Unknown int
}

// Evaluate judges the artifacts by the gate. now dates the exemptions. The
// artifacts are judged in the order given; pass them sorted by name for a
// stable record.
func Evaluate(gate release.ShapeLicenseGate, artifacts []Artifact, now time.Time) Evaluation {
	ev := Evaluation{Mode: gate.Mode, Artifacts: len(artifacts)}
	policy := PolicyOf(gate)
	for _, a := range artifacts {
		if a.Unscanned != "" {
			ev.Unscanned = append(ev.Unscanned, a.Name+" ("+a.Unscanned+")")
			continue
		}
		j := Judge(a.Components, policy, now)
		ev.Unknown += j.Unknown
		ev.Notes = append(ev.Notes, j.Notes...)
		for _, f := range j.Findings {
			line := fmt.Sprintf("%s: %s %s (%s)", a.Name, f.Component.Name, f.Component.Version, f.Expression)
			if f.Action == ActionBlock {
				ev.Blocking = append(ev.Blocking, line)
			} else {
				ev.Warning = append(ev.Warning, line)
			}
		}
	}
	return ev
}

// Refuses reports whether the verdict is one enforce refuses: a package the
// gate blocks, or an artifact whose licenses could not be read.
func (e Evaluation) Refuses() bool {
	return len(e.Blocking) > 0 || len(e.Unscanned) > 0
}

// Reason is the refusal reason of a verdict that refuses:
// release.RefusalLicenseGateBlocked when a package blocks (whatever else
// is unscanned), else release.RefusalLicenseGateUnscanned. "" when it does
// not refuse.
func (e Evaluation) Reason() string {
	switch {
	case len(e.Blocking) > 0:
		return release.RefusalLicenseGateBlocked
	case len(e.Unscanned) > 0:
		return release.RefusalLicenseGateUnscanned
	}
	return ""
}

// The outcomes a gate record's details name.
const (
	OutcomePassed  = "passed"
	OutcomeAudit   = "audit"
	OutcomeRefused = "refused"
)

// Summary is one line saying what the verdict is, without the mode: what
// refuses, or that nothing does.
func (e Evaluation) Summary() string {
	switch {
	case len(e.Blocking) > 0:
		return fmt.Sprintf("%d package(s) under a license the gate refuses: %s", len(e.Blocking), firstN(e.Blocking, 5))
	case len(e.Unscanned) > 0:
		return "licenses not read: " + strings.Join(e.Unscanned, ", ")
	}
	return fmt.Sprintf("%d artifact(s): nothing refused; %d warning(s), %d package(s) with no license recorded", e.Artifacts, len(e.Warning), e.Unknown)
}

// Gate is the verdict as the gate the promotion records, named
// release.LicenseGateGateName: passed when nothing refuses; when something
// does, failed with outcome "refused" under enforce (which the caller
// refuses the promotion with, recording nothing) and "audit" otherwise
// (recorded as "AUDIT (would refuse): ...", and admitted). Details carry the
// mode, the outcome, what blocks, warns and is unscanned, the notes, and the
// count of packages with no license (unknown_license).
func (e Evaluation) Gate() release.Gate {
	gate := release.Gate{
		Name: release.LicenseGateGateName, Status: release.GateStatusPassed, Summary: e.Summary(),
		Details: map[string]any{"mode": string(e.Mode), "outcome": OutcomePassed, "unknown_license": e.Unknown},
	}
	if len(e.Blocking) > 0 {
		gate.Details["blocking"] = e.Blocking
	}
	if len(e.Warning) > 0 {
		gate.Details["warning"] = e.Warning
	}
	if len(e.Unscanned) > 0 {
		gate.Details["unscanned"] = e.Unscanned
	}
	if len(e.Notes) > 0 {
		gate.Details["notes"] = e.Notes
	}
	if !e.Refuses() {
		return gate
	}
	gate.Status = release.GateStatusFailed
	if e.Mode == release.DeliveryEnforce {
		gate.Details["outcome"] = OutcomeRefused
		return gate
	}
	gate.Details["outcome"] = OutcomeAudit
	gate.Summary = "AUDIT (would refuse): " + gate.Summary
	return gate
}

// firstN joins the first n entries, and says how many more there are.
func firstN(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, "; ")
	}
	return strings.Join(items[:n], "; ") + fmt.Sprintf("; and %d more", len(items)-n)
}
