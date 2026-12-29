// Package licensegate is forge's license judgement: the packages a CycloneDX
// SBOM names, each one's license judged by a policy (allow, deny, dated
// exemptions, and go-licenses' categories when neither list is set), and the
// verdict of an env's delivery_policy.license_gate (release.ShapeLicenseGate)
// over the artifacts a release ships.
//
// It is the one judgement every place that applies a license policy shares,
// so a package one refuses is the package every other refuses:
//
//   - `forge security scan` judges a source tree's SBOM by forge.yaml
//     ci.license ([Judge]);
//   - forge's self-hosted promote judges a release's SBOMs by the env's
//     license_gate ([Evaluate]);
//   - a control plane that advertises release.CapabilityEnforcesLicenseGate
//     judges the same gate at its promote, from the licenses it read out of
//     each SBOM when the SBOM was recorded ([ParseCycloneDX], [Evaluate]).
//
// Nothing here reads a file, the network or a clock: the caller passes the
// SBOM bytes (or the components already read from them) and the time that
// dates the exemptions.
package licensegate
