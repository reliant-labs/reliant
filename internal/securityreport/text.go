package securityreport

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// WriteText prints the report for a person: what each scanner covered, then
// each finding with its suggested fixes (the first as "fix:", each
// alternative as "or:" — a secret's is how to mark a false positive), then
// the verdict.
func WriteText(w io.Writer, r *Report) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	p("Security scan of %s\n\n", r.Dir)

	c := r.Coverage
	p("Coverage\n")
	p("  %-16s %s\n", "sbom", coverageLine(c.SBOM.ScannerCoverage, func() string {
		return fmt.Sprintf("%d packages (%s)", c.SBOM.Packages, ecosystemsLine(c.SBOM.Ecosystems))
	}))
	p("  %-16s %s\n", "vulnerabilities", coverageLine(c.Vulnerabilities, func() string {
		if r.Vulnerabilities == nil {
			return "scanned"
		}
		db := r.Vulnerabilities.DB
		if db.BuiltAt.IsZero() {
			return "scanned"
		}
		return "scanned against the database built " + db.BuiltAt.Format("2006-01-02")
	}))
	p("  %-16s %s\n", "secrets", coverageLine(c.Secrets.ScannerCoverage, func() string {
		if c.Secrets.Scope == "history" {
			return "every commit of the checkout"
		}
		return "the files of the tree"
	}))
	p("  %-16s %s\n", "licenses", coverageLine(c.Licenses.ScannerCoverage, func() string {
		s := fmt.Sprintf("%s policy; %d packages with a license, %d without one (not judged)", c.Licenses.Policy, c.Licenses.Known, c.Licenses.Unknown)
		if top := sortedLicenses(c.Licenses.Licenses); len(top) > 0 {
			if len(top) > 5 {
				top = top[:5]
			}
			s += "; most common: " + strings.Join(top, ", ")
		}
		return s
	}))
	p("  %-16s %s\n", "actions", coverageLine(c.Actions.ScannerCoverage, func() string {
		return fmt.Sprintf("%d uses: references, %d pinned to a commit", c.Actions.References, c.Actions.Pinned)
	}))

	if len(r.Findings) > 0 {
		p("\nFindings\n")
		for _, f := range r.Findings {
			p("  %-5s %-15s %s\n", strings.ToUpper(string(f.Action)), f.Kind, f.Summary)
			if len(f.Locations) > 0 && f.Kind != KindSecret {
				p("        %s\n", strings.Join(f.Locations, ", "))
			}
			for i, s := range f.Suggested {
				label := "fix:"
				if i > 0 {
					label = " or:"
				}
				if s.Command != "" {
					p("        %s %s\n", label, s.Command)
				} else {
					p("        %s %s\n", label, s.Text)
				}
			}
		}
	}
	for _, n := range r.Notes {
		p("\nnote: %s\n", n)
	}

	p("\n")
	switch r.Verdict {
	case VerdictFail:
		p("FAIL: %s\n", countsLine(r.Counts))
	case VerdictIncomplete:
		p("INCOMPLETE: not scanned: %s\n", strings.Join(r.NotRun(), "; "))
	default:
		if len(r.Findings) > 0 {
			p("PASS (nothing blocks): %s\n", countsLine(r.Counts))
		} else {
			p("PASS: nothing found\n")
		}
	}
}

func coverageLine(c ScannerCoverage, ran func() string) string {
	switch c.Status {
	case StatusRan:
		return ran()
	case StatusSkipped:
		return "skipped: " + c.Reason
	}
	return "NOT RUN: " + c.Reason
}

func ecosystemsLine(m map[string]int) string {
	if len(m) == 0 {
		return "none found"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

func countsLine(counts map[Kind]map[Action]int) string {
	var parts []string
	for _, k := range []Kind{KindSecret, KindVulnerability, KindLicense, KindUnpinnedAction} {
		for _, a := range []Action{ActionBlock, ActionWarn} {
			if n := counts[k][a]; n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s %s", n, k, a))
			}
		}
	}
	if len(parts) == 0 {
		return "informational findings only"
	}
	return strings.Join(parts, ", ")
}
