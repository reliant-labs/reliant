package release

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// The license gate: what an env's delivery policy declares about the
// licenses of what a release ships (forge.LicensePolicy, delivery_policy.
// license_gate). forge judges it at the promotion of an env whose ledger is
// on this machine, from each shipping artifact's SBOM (pkg/licensegate); a
// control plane judges it at its promote with the same judgement, and forge
// declares it only to one that advertises [CapabilityEnforcesLicenseGate]
// ([BundleReader.CheckLicenseGate]).

// LicenseGateGateName is the name the gate's verdict is recorded under on a
// promotion. A caller-supplied gate of that name is refused where the policy
// runs the check.
const LicenseGateGateName = "license_gate"

// The refusal reasons of the license gate: the codes a pipeline branches on.
const (
	// RefusalLicenseGateBlocked: a package of a shipping artifact is
	// licensed under a license the env's license_gate refuses (in deny, not
	// in a non-empty allow, or one of the default forbidden licenses), and no
	// unexpired exemption covers it.
	RefusalLicenseGateBlocked = "license_gate_blocked"
	// RefusalLicenseGateUnscanned: a shipping artifact has no SBOM the
	// ledger holds (or, on a control plane, none whose licenses it has
	// read), so its licenses could not be read. Could not determine is
	// never a pass.
	RefusalLicenseGateUnscanned = "license_gate_unscanned"
)

// ShapeLicenseGate is the license gate (forge.LicensePolicy). Allow, when not
// empty, is the only licenses that pass; Deny refuses the licenses it names
// whatever Allow says; with both empty, the default policy applies: the
// licenses go-licenses classifies forbidden refuse, the restricted ones warn.
// A package with no license in its SBOM is counted and not judged.
type ShapeLicenseGate struct {
	Mode       DeliveryMode         `json:"mode"`
	Allow      []string             `json:"allow"`
	Deny       []string             `json:"deny"`
	Exemptions []ShapeLicenseExempt `json:"exemptions"`
}

// ShapeLicenseExempt exempts one package from the license gate: time-boxed,
// with its reason. Package is a package name or a purl prefix
// ("pkg:npm/left-pad", "pkg:golang/github.com/acme/").
type ShapeLicenseExempt struct {
	Package string `json:"package"`
	Reason  string `json:"reason"`
	Expires string `json:"expires"`
}

// canonical sorts every list and encodes an empty one as [].
func (g ShapeLicenseGate) canonical() ShapeLicenseGate {
	out := g
	out.Allow = sortedNonNil(g.Allow)
	out.Deny = sortedNonNil(g.Deny)
	out.Exemptions = append([]ShapeLicenseExempt{}, g.Exemptions...)
	sort.Slice(out.Exemptions, func(i, j int) bool { return out.Exemptions[i].Package < out.Exemptions[j].Package })
	return out
}

// validate holds the rules forge.LicensePolicy's checks hold in kcl/schema.k.
func (g ShapeLicenseGate) validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: shape delivery_policy: license_gate %s", ErrInvalid, fmt.Sprintf(format, a...))
	}
	if !g.Mode.Valid() {
		return bad("mode %q (expected off, audit or enforce)", g.Mode)
	}
	for _, l := range slices.Concat(g.Allow, g.Deny) {
		if strings.TrimSpace(l) == "" || l != strings.TrimSpace(l) || strings.ContainsAny(l, "\n\r\t") {
			return bad("names an empty, space-padded or multi-line license %q", l)
		}
	}
	for _, l := range g.Allow {
		if slices.Contains(g.Deny, l) {
			return bad("names %q in both allow and deny", l)
		}
	}
	seen := map[string]bool{}
	for _, e := range g.Exemptions {
		_, dateErr := time.Parse(time.DateOnly, e.Expires)
		switch {
		case strings.TrimSpace(e.Package) == "":
			return bad("exemption names no package")
		case strings.TrimSpace(e.Reason) == "":
			return bad("exemption of %s has no reason", e.Package)
		case !deliveryDateRE.MatchString(e.Expires) || dateErr != nil:
			return bad("exemption of %s expires %q (expected YYYY-MM-DD): an exemption is time-boxed", e.Package, e.Expires)
		case seen[e.Package]:
			return bad("exempts %s twice", e.Package)
		}
		seen[e.Package] = true
	}
	return nil
}
