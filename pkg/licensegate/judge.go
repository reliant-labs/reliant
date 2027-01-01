package licensegate

import (
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// Policy is a license policy: forge.yaml ci.license for `forge security
// scan`, an env's delivery_policy.license_gate ([PolicyOf]) at a promote.
type Policy struct {
	// Allowed are the license ids that pass. Set, any other known license
	// blocks. Empty (and Denied empty), the default policy applies: a
	// forbidden license blocks and a restricted one warns.
	Allowed []string
	// Denied are license ids that block whatever Allowed says (the license
	// gate's deny; forge.yaml ci.license has none).
	Denied []string
	// Exceptions exempt single packages, whatever their license.
	Exceptions []Exception
}

// Exception exempts one package from the license judgement.
type Exception struct {
	// Package is a package name ("lodash", "github.com/foo/bar") or a purl
	// prefix ("pkg:npm/lodash", "pkg:golang/github.com/foo/").
	Package string
	Reason  string
	// Expires is the last day the exception is honored; zero is none.
	Expires time.Time
}

// PolicyOf is an env's license gate as the judgement reads it. An exemption
// whose expiry is not a YYYY-MM-DD date is left out: an invalid date never
// becomes an unlimited exception.
func PolicyOf(g release.ShapeLicenseGate) Policy {
	p := Policy{Allowed: g.Allow, Denied: g.Deny}
	for _, e := range g.Exemptions {
		t, err := time.Parse(time.DateOnly, e.Expires)
		if err != nil {
			continue
		}
		p.Exceptions = append(p.Exceptions, Exception{Package: e.Package, Reason: e.Reason, Expires: t})
	}
	return p
}

// Action is what a license does to the verdict.
type Action string

// The actions; "" passes.
const (
	ActionBlock Action = "block"
	ActionWarn  Action = "warn"
)

// The policy kinds a [Judgement] names.
const (
	PolicyDefault   = "default"
	PolicyAllowlist = "allowlist"
	PolicyDenylist  = "denylist"
)

// Finding is one package whose license the policy blocks or warns on, and
// no live exception covers.
type Finding struct {
	Component Component
	// Expression is the license judged ([Component.Expression]).
	Expression string
	Action     Action
	// Why says why the license blocks or warns.
	Why string
	// Expired is the exception that covers the package but has expired,
	// nil when none does: it exempts nothing, and the finding says so.
	Expired *Exception
}

// Judgement is the policy applied to every package of one SBOM.
type Judgement struct {
	Findings []Finding
	// Policy is PolicyDefault, PolicyAllowlist or PolicyDenylist.
	Policy string
	// Known and Unknown count the redistributed packages that record a
	// license and those that record none (counted, never judged).
	Known, Unknown int
	// Licenses counts the packages under each license expression.
	Licenses map[string]int
	// Notes are what the judgement wants a person to know that is not a
	// finding: an exception that has expired, once per exception.
	Notes []string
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

// Judge judges each component's license by the policy. now decides
// exception expiry: an exception is honored through its Expires day.
func Judge(components []Component, policy Policy, now time.Time) Judgement {
	j := Judgement{Policy: PolicyDefault, Licenses: map[string]int{}}
	allowed, denied := licenseSet(policy.Allowed...), licenseSet(policy.Denied...)
	switch {
	case len(allowed) > 0:
		j.Policy = PolicyAllowlist
	case len(denied) > 0:
		j.Policy = PolicyDenylist
	}
	expiredSeen := map[string]bool{}
	for _, c := range components {
		if !c.redistributed() {
			continue
		}
		expr := c.Expression()
		if expr == "" {
			j.Unknown++
			continue
		}
		j.Known++
		j.Licenses[expr]++
		action, why := judgeLicense(expr, allowed, denied)
		if action == "" {
			continue
		}
		finding := Finding{Component: c, Expression: expr, Action: action, Why: why}
		if ex, expired := matchException(policy.Exceptions, c, now); ex != nil {
			if !expired {
				continue
			}
			if !expiredSeen[ex.Package] {
				expiredSeen[ex.Package] = true
				j.Notes = append(j.Notes, fmt.Sprintf("license exception for %s expired on %s: it exempts nothing", ex.Package, ex.Expires.Format(time.DateOnly)))
			}
			finding.Expired = ex
		}
		j.Findings = append(j.Findings, finding)
	}
	return j
}

// JudgeExpression is the action for one license expression under the
// policy's allow and deny lists, and why; "" passes. Exceptions are not
// consulted: they cover packages, not licenses.
func JudgeExpression(expr string, policy Policy) (Action, string) {
	return judgeLicense(expr, licenseSet(policy.Allowed...), licenseSet(policy.Denied...))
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

// matchException is the exception that covers c, if any, and whether it
// has expired at now. A live exception wins over an expired one.
func matchException(exceptions []Exception, c Component, now time.Time) (*Exception, bool) {
	var expired *Exception
	for i := range exceptions {
		ex := &exceptions[i]
		if !exceptionCovers(ex.Package, c) {
			continue
		}
		if ex.Expires.IsZero() || !now.After(ex.Expires.Add(24*time.Hour-time.Nanosecond)) {
			return ex, false
		}
		expired = ex
	}
	return expired, expired != nil
}

func exceptionCovers(name string, c Component) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	if name == c.Name {
		return true
	}
	return strings.HasPrefix(name, "pkg:") && strings.HasPrefix(c.PURL, name)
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
