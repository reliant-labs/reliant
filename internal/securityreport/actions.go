package securityreport

import (
	"fmt"
	"regexp"
	"strings"
)

// fullSHA is a git commit id: the only `uses:` reference that cannot be
// moved to other code after review. A tag or a branch can be.
var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ActionFindings checks every GitHub Actions `uses:` reference the SBOM
// names (syft's github-action and github-action-workflow packages) for a pin
// to a full commit SHA. An unpinned reference warns: the code it runs can be
// replaced after review (tj-actions/changed-files, CVE-2025-30066, rewrote
// its tags). GitHub's own actions (actions/*, github/*) warn at low
// severity, every other at medium. Known-vulnerable actions are the
// vulnerability scan's, not this check's.
func ActionFindings(components []Component) ([]Finding, ActionsCoverage) {
	cov := ActionsCoverage{ScannerCoverage: ScannerCoverage{Status: StatusRan}}
	var out []Finding
	for _, c := range components {
		if c.Type != "github-action" && c.Type != "github-action-workflow" {
			continue
		}
		cov.References++
		if fullSHA.MatchString(strings.ToLower(c.Version)) {
			cov.Pinned++
			continue
		}
		severity := "medium"
		if owner, _, _ := strings.Cut(c.Name, "/"); owner == "actions" || owner == "github" {
			severity = "low"
		}
		repo := actionRepo(c.Name)
		pkg := c.Package
		ref := c.Name + "@" + c.Version
		out = append(out, Finding{
			Kind:      KindUnpinnedAction,
			Action:    ActionWarn,
			Severity:  severity,
			ID:        ref,
			Package:   &pkg,
			Locations: c.Locations,
			Summary:   fmt.Sprintf("uses: %s is pinned to %q, a ref that can move, not a commit", ref, c.Version),
			Suggested: []Suggestion{
				{
					Command: fmt.Sprintf("git ls-remote https://github.com/%s %s", repo, shellQuote(c.Version)),
					Text:    fmt.Sprintf("read the commit %s points at, then write `uses: %s@<commit-sha> # %s`", c.Version, c.Name, c.Version),
				},
			},
		})
	}
	return out, cov
}

// actionRepo is the repository of an action reference: owner/repo, without
// the path of an action in a subdirectory (owner/repo/sub) or of a reusable
// workflow (owner/repo/.github/workflows/x.yml).
func actionRepo(name string) string {
	parts := strings.SplitN(name, "/", 3)
	if len(parts) < 2 {
		return name
	}
	return parts[0] + "/" + parts[1]
}
