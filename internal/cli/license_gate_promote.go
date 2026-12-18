package cli

// license_gate at a self-hosted promote: the licenses of what a release ships,
// read from each shipping artifact's SBOM in this machine's ledger and judged
// by the env's delivery_policy.license_gate (forge.LicensePolicy).
//
// WHERE. checkPromotionPolicy runs it after vuln_gate and provenance_sbom and
// before the approval hook, for an env whose ledger is on this machine. An env
// that delivers through a control plane is judged by the control plane, in
// its promotion transaction, with the same judgement; forge declares a gate
// only to one that advertises release.CapabilityEnforcesLicenseGate
// (BundleReader.CheckLicenseGate), and judges nothing here for such an env.
//
// THE JUDGEMENT is pkg/licensegate's, the one `forge security scan` applies
// to a source tree and a control plane applies at its promote: deny refuses the licenses it names, a non-empty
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
	"time"

	"github.com/reliant-labs/forge/pkg/licensegate"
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
		// A control plane judges its own promotions, and only a machine
		// ledger holds the SBOM bytes here.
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
// pass. Nil when the gate is off. The judgement is pkg/licensegate's, the one
// a control plane that judges license_gate applies too.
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

	ships := shippingArtifacts(in.Release)
	slices.Sort(ships)
	artifacts := make([]licensegate.Artifact, 0, len(ships)+1)
	for _, name := range ships {
		artifacts = append(artifacts, readLicenseArtifact(name, in.Release.Artifacts[name].SBOM, in.SBOM))
	}
	if len(ships) == 0 && !allArtifactsNotApplicable(in.Release) {
		artifacts = append(artifacts, licensegate.Artifact{Name: "release " + in.Version, Unscanned: "it names no artifact an SBOM describes"})
	}
	ev := licensegate.Evaluate(in.Gate, artifacts, now)
	gate := ev.Gate()
	if !ev.Refuses() {
		for _, w := range ev.Warning {
			fmt.Fprintf(out, "[deploy] Note: %s's license_gate warns: %s\n", in.Env, w)
		}
		return &gate, nil
	}
	if mode == release.DeliveryEnforce {
		return nil, &promoteRefusedError{Reason: ev.Reason(), Detail: fmt.Sprintf(
			"%s's delivery_policy.license_gate is enforce, and release %s has %s.\n"+
				"  Replace the package, exempt it (forge.LicenseExemption {package, reason, expires} in license_gate.exemptions), "+
				"or set license_gate's mode to \"audit\"; `forge security scan` shows the same verdict on the source tree",
			in.Env, in.Version, ev.Summary())}
	}
	fmt.Fprintf(out, "[deploy] Note: %s's license_gate would refuse this promotion: %s\n", in.Env, gate.Summary)
	return &gate, nil
}

// readLicenseArtifact is one shipping artifact as the gate judges it: the
// packages of its SBOM in this ledger, or why they could not be read.
func readLicenseArtifact(name string, ref *release.SBOMRef, sbom func(digest string) ([]byte, error)) licensegate.Artifact {
	if !ref.HasSBOM() {
		why := "no SBOM"
		if ref != nil && ref.Reason != "" {
			why = ref.Reason
		}
		return licensegate.Artifact{Name: name, Unscanned: why}
	}
	data, err := sbom(ref.Digest)
	if err != nil {
		return licensegate.Artifact{Name: name, Unscanned: fmt.Sprintf("its SBOM %s is not in this ledger: %v", ref.Digest, err)}
	}
	components, err := licensegate.ParseCycloneDX(data)
	if err != nil {
		return licensegate.Artifact{Name: name, Unscanned: err.Error()}
	}
	return licensegate.Artifact{Name: name, Components: components}
}
