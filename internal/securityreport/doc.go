// Package securityreport assembles `forge security scan`: one document,
// forge.dev/security-report/v1, from the scans forge already runs on a source
// tree — syft's SBOM, grype's findings over it (the vuln-list document),
// gitleaks' report — plus two judgements read straight off the SBOM: each
// package's license against the project's license policy, and each GitHub
// Actions `uses:` reference that is not pinned to a commit.
//
// It scans nothing and runs nothing. The CLI (internal/cli/security_scan.go)
// runs the pinned tools and hands this package their output; everything here
// is a pure function of those bytes, so it is tested without syft, grype or
// gitleaks.
//
// # What a finding is
//
// Every finding has a kind (vulnerability, secret, license, unpinned-action),
// an action (block, warn, info) and at least one suggested fix: a forge
// command when one applies (`forge vuln patch <dir> <id>` for a finding the
// deterministic patcher can route), else the manual step. The report's
// verdict is fail when any finding blocks, incomplete when a scanner that was
// asked for could not run, and pass otherwise: an unscanned tree is never a
// pass.
//
//forge:exclude-contract: pure document assembly from tool output, no IO and no injected collaborators
package securityreport
