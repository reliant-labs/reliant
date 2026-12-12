package securityreport

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// LicensePolicy is the project's license policy: forge.yaml ci.license, the
// same allowlist and exceptions the license-check gate row (go-licenses)
// applies to Go modules, applied here to every package the SBOM names.
type LicensePolicy struct {
	// Allowed are the license ids that pass. Set, any other known license
	// blocks. Empty (and Denied empty), the default policy applies: a
	// forbidden license blocks and a restricted one warns.
	Allowed []string
	// Denied are license ids that block whatever Allowed says (the license
	// gate's deny; forge.yaml ci.license has none).
	Denied []string
	// Exceptions exempt single packages, whatever their license.
	Exceptions []LicenseException
}

// LicenseException exempts one package from the license judgement.
type LicenseException struct {
	// Package is a package name ("lodash", "github.com/foo/bar") or a purl
	// prefix ("pkg:npm/lodash", "pkg:golang/github.com/foo/").
	Package string
	Reason  string
	// Expires is the last day the exception is honored; zero is none.
	Expires time.Time
}

// The license categories of go-licenses' classifier
// (github.com/google/licenseclassifier), so the default policy here judges a
// license as the Go license-check row does: forbidden blocks there and here;
// restricted also blocks there, and warns here, because outside Go an LGPL
// dependency (psycopg2, for one) is routine and the SBOM's license data is
// sparser than go-licenses' reading of the module source.
var (
	forbiddenLicenses = licenseSet(
		"AGPL-1.0", "AGPL-3.0",
		"CC-BY-NC-1.0", "CC-BY-NC-2.0", "CC-BY-NC-2.5", "CC-BY-NC-3.0", "CC-BY-NC-4.0",
		"CC-BY-NC-ND-1.0", "CC-BY-NC-ND-2.0", "CC-BY-NC-ND-2.5", "CC-BY-NC-ND-3.0", "CC-BY-NC-ND-4.0",
		"CC-BY-NC-SA-1.0", "CC-BY-NC-SA-2.0", "CC-BY-NC-SA-2.5", "CC-BY-NC-SA-3.0", "CC-BY-NC-SA-4.0",
		"Commons-Clause", "Facebook-2-Clause", "Facebook-3-Clause", "Facebook-Examples", "WTFPL",
	)
	restrictedLicenses = licenseSet(
		"BCL",
		"CC-BY-ND-1.0", "CC-BY-ND-2.0", "CC-BY-ND-2.5", "CC-BY-ND-3.0", "CC-BY-ND-4.0",
		"CC-BY-SA-1.0", "CC-BY-SA-2.0", "CC-BY-SA-2.5", "CC-BY-SA-3.0", "CC-BY-SA-4.0",
		"GPL-1.0", "GPL-2.0", "GPL-2.0-with-autoconf-exception", "GPL-2.0-with-bison-exception",
		"GPL-2.0-with-classpath-exception", "GPL-2.0-with-font-exception", "GPL-2.0-with-GCC-exception",
		"GPL-3.0", "GPL-3.0-with-autoconf-exception", "GPL-3.0-with-GCC-exception",
		"LGPL-2.0", "LGPL-2.1", "LGPL-3.0",
		"NPL-1.0", "NPL-1.1", "OSL-1.0", "OSL-1.1", "OSL-2.0", "OSL-2.1", "OSL-3.0",
		"QPL-1.0", "Sleepycat",
	)
)

func licenseSet(ids ...string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[normalizeLicense(id)] = true
	}
	return m
}

// normalizeLicense folds the SPDX spellings of one license together:
// case, and the -only / -or-later / + suffixes (GPL-3.0-only is GPL-3.0).
func normalizeLicense(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, suffix := range []string{"-only", "-or-later", "+"} {
		id = strings.TrimSuffix(id, suffix)
	}
	return id
}

// LicenseFindings judges each component's license by the policy, and
// returns the coverage beside the findings. now decides exception expiry.
func LicenseFindings(components []Component, policy LicensePolicy, now time.Time) ([]Finding, LicenseCoverage, []string) {
	cov := LicenseCoverage{ScannerCoverage: ScannerCoverage{Status: StatusRan}, Policy: "default", Licenses: map[string]int{}}
	allowed, denied := map[string]bool{}, map[string]bool{}
	for _, a := range policy.Allowed {
		allowed[normalizeLicense(a)] = true
	}
	for _, d := range policy.Denied {
		denied[normalizeLicense(d)] = true
	}
	switch {
	case len(allowed) > 0:
		cov.Policy = "allowlist"
	case len(denied) > 0:
		cov.Policy = "denylist"
	}
	var out []Finding
	expiredSeen := map[string]bool{}
	var notes []string
	for _, c := range components {
		if c.Type == "github-action" || c.Type == "github-action-workflow" {
			// A workflow's `uses:` is not a dependency the project
			// redistributes; its license is not the project's concern.
			continue
		}
		if len(c.Licenses) == 0 {
			cov.Unknown++
			continue
		}
		cov.Known++
		expr := c.Licenses[0]
		if len(c.Licenses) > 1 {
			parts := make([]string, len(c.Licenses))
			for i, license := range c.Licenses {
				parts[i] = "(" + license + ")"
			}
			expr = strings.Join(parts, " AND ")
		}
		cov.Licenses[expr]++
		action, why := judgeLicense(expr, allowed, denied)
		if action == "" {
			continue
		}
		pkg := c.Package
		finding := Finding{
			Kind:      KindLicense,
			Action:    action,
			Severity:  map[Action]string{ActionBlock: "high", ActionWarn: "medium"}[action],
			ID:        expr,
			Package:   &pkg,
			Locations: c.Locations,
			Summary:   fmt.Sprintf("%s %s is licensed %s: %s", c.Name, c.Version, expr, why),
		}
		if ex, expired := matchException(policy.Exceptions, c.Package, now); ex != nil {
			if !expired {
				continue
			}
			if !expiredSeen[ex.Package] {
				expiredSeen[ex.Package] = true
				notes = append(notes, fmt.Sprintf("license exception for %s expired on %s: it exempts nothing", ex.Package, ex.Expires.Format(time.DateOnly)))
			}
			finding.Summary += fmt.Sprintf(" (its exception expired on %s)", ex.Expires.Format(time.DateOnly))
		}
		finding.Suggested = []Suggestion{
			{Text: fmt.Sprintf("replace %s with a package under a license the project accepts", c.Name)},
			{Text: fmt.Sprintf("accepted on terms you can state: add {module: %s, reason: <the license and the terms>, expires: <YYYY-MM-DD>} to ci.license.exceptions in forge.yaml", c.Name)},
		}
		if cov.Policy == "allowlist" {
			finding.Suggested = append(finding.Suggested, Suggestion{Text: fmt.Sprintf("acceptable for every package: add %s to ci.license.allowed in forge.yaml", expr)})
		}
		out = append(out, finding)
	}
	return out, cov, notes
}

// judgeLicense is the action for one license expression, and why; "" passes.
// A license that can be chosen around (an OR) is judged by its best choice.
func judgeLicense(expr string, allowed, denied map[string]bool) (Action, string) {
	if len(allowed) > 0 || len(denied) > 0 {
		ok, parsed := evalLicense(expr, func(id string) bool {
			id = normalizeLicense(id)
			return (len(allowed) == 0 || allowed[id]) && !denied[id]
		})
		switch {
		case ok:
			return "", ""
		case len(denied) > 0:
			return ActionBlock, "no license choice satisfies the allow and deny policy"
		case !parsed:
			return ActionWarn, "not an SPDX expression forge can judge against ci.license.allowed; check it by hand"
		}
		return ActionBlock, "not in ci.license.allowed"
	}
	// The default policy judges an OR by its most permissive alternative.
	if ok, _ := evalLicense(expr, func(id string) bool { return !forbiddenLicenses[normalizeLicense(id)] }); !ok {
		return ActionBlock, "a forbidden license (go-licenses' classification)"
	}
	if ok, _ := evalLicense(expr, func(id string) bool { return !restrictedLicenses[normalizeLicense(id)] }); !ok {
		return ActionWarn, "a restricted license (go-licenses' classification)"
	}
	return "", ""
}

// matchException is the exception that covers p, if any, and whether it
// has expired at now. A live exception wins over an expired one.
func matchException(exceptions []LicenseException, p Package, now time.Time) (*LicenseException, bool) {
	var expired *LicenseException
	for i := range exceptions {
		ex := &exceptions[i]
		if !exceptionCovers(ex.Package, p) {
			continue
		}
		if ex.Expires.IsZero() || !now.After(ex.Expires.Add(24*time.Hour-time.Nanosecond)) {
			return ex, false
		}
		expired = ex
	}
	return expired, expired != nil
}

func exceptionCovers(name string, p Package) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	if name == p.Name {
		return true
	}
	return strings.HasPrefix(name, "pkg:") && strings.HasPrefix(p.PURL, name)
}

// evalLicense evaluates an SPDX license expression (ids joined by AND, OR
// and WITH, in parentheses) with ok saying whether one license id passes.
// parsed is false when expr is not such an expression (a free-text license
// name with spaces, say); ok is then ok of the whole text as one id.
func evalLicense(expr string, ok func(id string) bool) (result, parsed bool) {
	p := &licenseParser{tokens: tokenizeLicense(expr), ok: ok}
	v, good := p.or()
	if !good || p.pos != len(p.tokens) {
		return ok(expr), false
	}
	return v, true
}

func tokenizeLicense(s string) []string {
	s = strings.NewReplacer("(", " ( ", ")", " ) ").Replace(s)
	return strings.Fields(s)
}

type licenseParser struct {
	tokens []string
	pos    int
	ok     func(string) bool
}

func (p *licenseParser) peek() string {
	if p.pos < len(p.tokens) {
		return p.tokens[p.pos]
	}
	return ""
}

func (p *licenseParser) or() (bool, bool) {
	v, good := p.and()
	for good && strings.EqualFold(p.peek(), "OR") {
		p.pos++
		var w bool
		w, good = p.and()
		v = v || w
	}
	return v, good
}

func (p *licenseParser) and() (bool, bool) {
	v, good := p.term()
	for good && strings.EqualFold(p.peek(), "AND") {
		p.pos++
		var w bool
		w, good = p.term()
		v = v && w
	}
	return v, good
}

func (p *licenseParser) term() (bool, bool) {
	t := p.peek()
	switch {
	case t == "(":
		p.pos++
		v, good := p.or()
		if !good || p.peek() != ")" {
			return false, false
		}
		p.pos++
		return v, true
	case t == "" || t == ")" || isLicenseOperator(t):
		return false, false
	}
	p.pos++
	if strings.EqualFold(p.peek(), "WITH") {
		// An exception (Classpath-exception-2.0) only widens what the
		// license permits; the license decides.
		p.pos += 2
		if p.pos > len(p.tokens) {
			return false, false
		}
	}
	return p.ok(t), true
}

func isLicenseOperator(t string) bool {
	return strings.EqualFold(t, "AND") || strings.EqualFold(t, "OR") || strings.EqualFold(t, "WITH")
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
