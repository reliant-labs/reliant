package cli

// license_gate at a self-hosted promote: the licenses of what a release ships,
// read from each shipping artifact's SBOM in this machine's ledger and judged
// by the env's delivery_policy.license_gate (forge.LicensePolicy).
//
// WHERE. checkPromotionPolicy runs it after vuln_gate and provenance_sbom and
// before the approval hook, for an env whose ledger is on this machine — the
// only kind that can declare it: no control plane judges a license gate yet,
// so forge.Bundle refuses one on an env that delivers through a control
// plane, and forge judges nothing here for such an env.
//
// THE JUDGEMENT is internal/securityreport's, the one `forge security scan`
// applies to a source tree: deny refuses the licenses it names, a non-empty
// allow refuses every other, and with neither, go-licenses' forbidden
// licenses refuse and its restricted ones warn. A package whose SBOM records
// no license is counted, never judged. An artifact with no SBOM this ledger
// holds is unscanned, which enforce refuses: could not determine is never a
// pass.
//
// WHAT IS RECORDED. Every run leaves a gate named license_gate on the
// promotion: the mode, the outcome (passed, audit, refused), what blocks,
// what warns, and the count of packages with no license.

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/securityreport"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	licenseGateGateName = release.LicenseGateGateName

	// reasonLicenseGateBlocked: a package's license the env's
	// license_gate refuses. exitRefused.
	reasonLicenseGateBlocked = release.RefusalLicenseGateBlocked
	// reasonLicenseGateUnscanned: a shipping artifact with no SBOM to read
	// its licenses from, under enforce. exitRefused.
	reasonLicenseGateUnscanned = release.RefusalLicenseGateUnscanned
)

// licensePromoteInput is the promotion the license gate judges.
type licensePromoteInput struct {
	Env, Version string
	Gate         release.ShapeLicenseGate
	Release      *release.Release
	// SBOM reads an SBOM by digest from the env's ledger.
	SBOM func(digest string) ([]byte, error)
	// Gates are the gates the caller passed (--gate).
	Gates []release.Gate
	// Now dates exemptions; nil is time.Now.
	Now func() time.Time
}

// checkPromotionLicenseGate is the license gate of a promotion to an env
// whose ledger is this machine's. Nil when the env declares none.
func checkPromotionLicenseGate(ctx context.Context, out io.Writer, ledger envLedger, pol *release.ShapeDeliveryPolicy, in promotionCheckInput) ([]release.Gate, error) {
	if pol == nil || pol.LicenseGate == nil || ledger.Releases == nil {
		return nil, nil
	}
	m, ok := ledger.Releases.(machineReleaseLedger)
	if !ok {
		// Only a machine ledger can declare one (forge.Bundle refuses it
		// with a control plane), and only it holds the SBOM bytes here.
		return nil, nil
	}
	rel, err := ledger.Releases.Get(ctx, in.Version)
	if err != nil || rel == nil {
		return nil, nil //nolint:nilerr // computePromotePlan reports an unreadable release
	}
	gate, err := judgeLicenseGate(out, licensePromoteInput{
		Env: in.Env, Version: in.Version, Gate: *pol.Resolved().LicenseGate, Release: rel,
		SBOM: m.store.GetSBOM, Gates: in.Gates,
	})
	if err != nil || gate == nil {
		return nil, err
	}
	return []release.Gate{*gate}, nil
}

// judgeLicenseGate judges the release's shipping artifacts by the gate, and
// returns the gate to record: a refusal under enforce, an audit note, or a
// pass. Nil when the gate is off.
func judgeLicenseGate(out io.Writer, in licensePromoteInput) (*release.Gate, error) {
	mode := in.Gate.Mode
	if mode == release.DeliveryOff || in.Release == nil {
		return nil, nil
	}
	for _, g := range in.Gates {
		if g.Name == licenseGateGateName {
			return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf(
				"--gate %s: %q is the name env %s's delivery policy records its own verdict under; name your check something else",
				g.Name, g.Name, in.Env)}
		}
	}
	now := time.Now()
	if in.Now != nil {
		now = in.Now()
	}
	policy := licenseGatePolicy(in.Gate)

	var blocking, warning, unscanned, notes []string
	unknown := 0
	ships := shippingArtifacts(in.Release)
	slices.Sort(ships)
	for _, name := range ships {
		ref := in.Release.Artifacts[name].SBOM
		if !ref.HasSBOM() {
			why := "no SBOM"
			if ref != nil && ref.Reason != "" {
				why = ref.Reason
			}
			unscanned = append(unscanned, name+" ("+why+")")
			continue
		}
		data, err := in.SBOM(ref.Digest)
		if err != nil {
			unscanned = append(unscanned, fmt.Sprintf("%s (its SBOM %s is not in this ledger: %v)", name, ref.Digest, err))
			continue
		}
		components, err := securityreport.ParseCycloneDX(data)
		if err != nil {
			unscanned = append(unscanned, fmt.Sprintf("%s (%v)", name, err))
			continue
		}
		findings, cov, n := securityreport.LicenseFindings(components, policy, now)
		unknown += cov.Unknown
		notes = append(notes, n...)
		for _, f := range findings {
			line := fmt.Sprintf("%s: %s %s (%s)", name, f.Package.Name, f.Package.Version, f.ID)
			if f.Action == securityreport.ActionBlock {
				blocking = append(blocking, line)
			} else {
				warning = append(warning, line)
			}
		}
	}
	if len(ships) == 0 && !allArtifactsNotApplicable(in.Release) {
		unscanned = append(unscanned, "release "+in.Version+" (it names no artifact an SBOM describes)")
	}

	gate := release.Gate{
		Name: licenseGateGateName, Status: release.GateStatusPassed,
		Details: map[string]any{"mode": string(mode), "outcome": "passed", "unknown_license": unknown},
	}
	if len(blocking) > 0 {
		gate.Details["blocking"] = blocking
	}
	if len(warning) > 0 {
		gate.Details["warning"] = warning
	}
	if len(unscanned) > 0 {
		gate.Details["unscanned"] = unscanned
	}
	if len(notes) > 0 {
		gate.Details["notes"] = notes
	}
	switch {
	case len(blocking) > 0:
		gate.Status = release.GateStatusFailed
		gate.Summary = fmt.Sprintf("%d package(s) under a license the gate refuses: %s", len(blocking), firstN(blocking, 5))
	case len(unscanned) > 0:
		gate.Status = release.GateStatusFailed
		gate.Summary = "licenses not read: " + strings.Join(unscanned, ", ")
	default:
		gate.Summary = fmt.Sprintf("%d artifact(s): nothing refused; %d warning(s), %d package(s) with no license recorded", len(ships), len(warning), unknown)
		for _, w := range warning {
			fmt.Fprintf(out, "[deploy] Note: %s's license_gate warns: %s\n", in.Env, w)
		}
		return &gate, nil
	}

	if mode == release.DeliveryEnforce {
		reason := reasonLicenseGateBlocked
		if len(blocking) == 0 {
			reason = reasonLicenseGateUnscanned
		}
		return nil, &promoteRefusedError{Reason: reason, Detail: fmt.Sprintf(
			"%s's delivery_policy.license_gate is enforce, and release %s has %s.\n"+
				"  Replace the package, exempt it (forge.LicenseExemption {package, reason, expires} in license_gate.exemptions), "+
				"or set license_gate's mode to \"audit\"; `forge security scan` shows the same verdict on the source tree",
			in.Env, in.Version, gate.Summary)}
	}
	gate.Details["outcome"] = "audit"
	gate.Summary = "AUDIT (would refuse): " + gate.Summary
	fmt.Fprintf(out, "[deploy] Note: %s's license_gate would refuse this promotion: %s\n", in.Env, gate.Summary)
	return &gate, nil
}

// licenseGatePolicy is the gate as the shared judgement reads it.
func licenseGatePolicy(g release.ShapeLicenseGate) securityreport.LicensePolicy {
	p := securityreport.LicensePolicy{Allowed: g.Allow, Denied: g.Deny}
	for _, e := range g.Exemptions {
		t, err := time.Parse(time.DateOnly, e.Expires)
		if err != nil {
			continue // Invalid dates never become unlimited exceptions.
		}
		p.Exceptions = append(p.Exceptions, securityreport.LicenseException{Package: e.Package, Reason: e.Reason, Expires: t})
	}
	return p
}

// firstN joins the first n entries, and says how many more there are.
func firstN(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, "; ")
	}
	return strings.Join(items[:n], "; ") + fmt.Sprintf("; and %d more", len(items)-n)
}
