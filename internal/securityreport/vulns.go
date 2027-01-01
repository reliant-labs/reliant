package securityreport

import (
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/internal/vulnscan"
)

// PatchRoute says whether `forge vuln patch` can bump a finding's package
// deterministically in this tree, and when it cannot, why. The CLI answers it
// from a vulnpatch plan of the same findings, so a suggested patch command is
// one the patcher would carry out, never a guess from the package type.
type PatchRoute func(id string, pkg vulnscan.Package) (routable bool, reason string)

// VulnFindings turns a vuln-list document of the tree at patchDir into
// findings. patchDir is the directory argument `forge vuln patch` takes for
// the tree (".", "./web"). route nil routes nothing.
func VulnFindings(doc vulnscan.Document, patchDir string, route PatchRoute) []Finding {
	out := make([]Finding, 0, len(doc.Findings))
	for _, f := range doc.Findings {
		pkg := f.Package
		finding := Finding{
			Kind:      KindVulnerability,
			Action:    vulnAction(f.Action),
			Severity:  string(f.Severity),
			ID:        f.ID,
			Package:   &Package{Name: pkg.Name, Version: pkg.Version, PURL: pkg.PURL, Type: pkg.Type},
			Locations: f.Locations,
			FixedIn:   f.FixedIn,
			URL:       f.URL,
		}
		finding.Summary = fmt.Sprintf("%s %s: %s %s", pkg.Name, pkg.Version, f.Severity, f.ID)
		if f.KEV {
			finding.Summary += " (known exploited)"
		}
		finding.Suggested = vulnSuggestions(f, patchDir, route)
		out = append(out, finding)
	}
	return out
}

func vulnAction(a vulnscan.Action) Action {
	switch a {
	case vulnscan.ActionBlock:
		return ActionBlock
	case vulnscan.ActionWarn:
		return ActionWarn
	}
	return ActionInfo
}

func vulnSuggestions(f vulnscan.DocumentFinding, patchDir string, route PatchRoute) []Suggestion {
	pkg := f.Package
	where := ""
	if len(f.Locations) > 0 {
		where = " in " + strings.Join(f.Locations, ", ")
	}
	exempt := Suggestion{
		Text: fmt.Sprintf("if %s cannot reach this code, accept it for a while: add {id: %s, reason: <why>, expires: <YYYY-MM-DD>} to ci.vuln_scan.exemptions in forge.yaml", pkg.Name, f.ID),
	}
	if f.Exemption != nil {
		return []Suggestion{{Text: fmt.Sprintf("exempt until %s (%s); fix it before then", f.Exemption.Expires, f.Exemption.Reason)}}
	}
	if !f.Fixable() || len(f.FixedIn) == 0 {
		state := f.FixState
		if state == "" {
			state = "unknown"
		}
		return []Suggestion{
			{Text: fmt.Sprintf("no fixed version of %s (fix state: %s): replace the package, or remove the code path that uses it", pkg.Name, state)},
			exempt,
		}
	}
	fix := strings.Join(f.FixedIn, " or ")
	manual := Suggestion{Text: fmt.Sprintf("bump %s from %s to %s%s", pkg.Name, pkg.Version, fix, where)}
	if route != nil {
		ok, reason := route(f.ID, pkg)
		if ok {
			return []Suggestion{
				{Command: fmt.Sprintf("forge vuln patch %s %s --verify", shellQuote(patchDir), f.ID), Text: fmt.Sprintf("bump %s to %s with the ecosystem's own tool and run the project's gate", pkg.Name, fix)},
				manual,
			}
		}
		if reason != "" {
			manual.Text += " (forge vuln patch: " + reason + ")"
		}
	}
	return []Suggestion{manual, exempt}
}

// shellQuote quotes s for a POSIX shell when it needs it.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/-@:+=,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
