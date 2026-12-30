package securityreport

import (
	"fmt"
	"sort"
	"time"

	"github.com/reliant-labs/forge/pkg/licensegate"
)

// LicensePolicy is the project's license policy: forge.yaml ci.license, the
// same allowlist and exceptions the license-check gate row (go-licenses)
// applies to Go modules, applied here to every package the SBOM names. The
// judgement is pkg/licensegate's, which an env's license_gate is judged by
// too.
type LicensePolicy = licensegate.Policy

// LicenseException exempts one package from the license judgement.
type LicenseException = licensegate.Exception

// LicenseFindings judges each component's license by the policy, and
// returns the coverage beside the findings. now decides exception expiry.
func LicenseFindings(components []Component, policy LicensePolicy, now time.Time) ([]Finding, LicenseCoverage, []string) {
	judged := make([]licensegate.Component, len(components))
	for i, c := range components {
		judged[i] = c.licenseComponent()
	}
	j := licensegate.Judge(judged, policy, now)
	cov := LicenseCoverage{
		ScannerCoverage: ScannerCoverage{Status: StatusRan}, Policy: j.Policy,
		Known: j.Known, Unknown: j.Unknown, Licenses: j.Licenses,
	}
	out := make([]Finding, 0, len(j.Findings))
	for _, f := range j.Findings {
		c := f.Component
		action := Action(f.Action)
		finding := Finding{
			Kind:      KindLicense,
			Action:    action,
			Severity:  map[Action]string{ActionBlock: "high", ActionWarn: "medium"}[action],
			ID:        f.Expression,
			Package:   &Package{Name: c.Name, Version: c.Version, PURL: c.PURL, Type: c.Type},
			Locations: c.Locations,
			Summary:   fmt.Sprintf("%s %s is licensed %s: %s", c.Name, c.Version, f.Expression, f.Why),
		}
		if f.Expired != nil {
			finding.Summary += fmt.Sprintf(" (its exception expired on %s)", f.Expired.Expires.Format(time.DateOnly))
		}
		finding.Suggested = []Suggestion{
			{Text: fmt.Sprintf("replace %s with a package under a license the project accepts", c.Name)},
			{Text: fmt.Sprintf("accepted on terms you can state: add {module: %s, reason: <the license and the terms>, expires: <YYYY-MM-DD>} to ci.license.exceptions in forge.yaml", c.Name)},
		}
		if cov.Policy == licensegate.PolicyAllowlist {
			finding.Suggested = append(finding.Suggested, Suggestion{Text: fmt.Sprintf("acceptable for every package: add %s to ci.license.allowed in forge.yaml", f.Expression)})
		}
		out = append(out, finding)
	}
	return out, cov, j.Notes
}

// sortedLicenses is the coverage's license names, for text output.
func sortedLicenses(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if m[out[i]] != m[out[j]] {
			return m[out[i]] > m[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}
