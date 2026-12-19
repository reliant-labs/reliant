package securityreport

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// gitleaksFinding is the part of a gitleaks JSON report entry this package
// reads. The secret and the matched text are never read, redacted or not: the
// report names where a secret is, never what it is.
type gitleaksFinding struct {
	RuleID      string `json:"RuleID"`
	Description string `json:"Description"`
	File        string `json:"File"`
	StartLine   int    `json:"StartLine"`
	Commit      string `json:"Commit"`
	Fingerprint string `json:"Fingerprint"`
}

// SecretFindings reads a gitleaks JSON report (`--report-format json`) of
// the tree at root into findings, with each file relative to root. Each
// blocks: a committed credential is never a warning. An empty report
// (gitleaks writes `[]`, or nothing) is no finding.
func SecretFindings(report []byte, root string) ([]Finding, error) {
	if strings.TrimSpace(string(report)) == "" {
		return []Finding{}, nil
	}
	var entries []gitleaksFinding
	if err := json.Unmarshal(report, &entries); err != nil {
		return nil, fmt.Errorf("read the gitleaks report: %w", err)
	}
	out := make([]Finding, 0, len(entries))
	for _, e := range entries {
		e.File = relativeTo(root, e.File)
		loc := e.File
		if e.StartLine > 0 {
			loc = fmt.Sprintf("%s:%d", e.File, e.StartLine)
		}
		where := loc
		if e.Commit != "" {
			where = fmt.Sprintf("%s (commit %s)", loc, shortCommit(e.Commit))
		}
		desc := e.RuleID
		if desc == "" {
			desc = e.Description
		}
		id := e.RuleID
		if e.Fingerprint != "" {
			id = e.Fingerprint
		}
		out = append(out, Finding{
			Kind:      KindSecret,
			Action:    ActionBlock,
			Severity:  "high",
			ID:        id,
			Summary:   fmt.Sprintf("%s at %s", desc, where),
			Locations: []string{loc},
			Suggested: []Suggestion{
				{Text: "revoke the credential at its issuer and issue a new one, then keep it in a secret store (`forge secret`) instead of the tree: deleting it in a later commit leaves it in the history"},
				{Text: fmt.Sprintf("not a secret (a test fixture, a public key): add %q to .gitleaksignore, or a `gitleaks:allow` comment on the line", fingerprintOr(e))},
			},
		})
	}
	return out, nil
}

// relativeTo is file relative to root, slash-separated, when it lies under
// root: a file scan names absolute paths, a history scan repository ones.
func relativeTo(root, file string) string {
	if root == "" || !filepath.IsAbs(file) {
		return file
	}
	rel, err := filepath.Rel(root, file)
	if err != nil || strings.HasPrefix(rel, "..") {
		return file
	}
	return filepath.ToSlash(rel)
}

func shortCommit(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

// fingerprintOr is the .gitleaksignore line for the entry: gitleaks'
// fingerprint, else the file:rule:line form gitleaks reads for a file scan.
func fingerprintOr(e gitleaksFinding) string {
	if e.Fingerprint != "" {
		return e.Fingerprint
	}
	return fmt.Sprintf("%s:%s:%d", e.File, e.RuleID, e.StartLine)
}
