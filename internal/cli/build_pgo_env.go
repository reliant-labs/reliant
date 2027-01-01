package cli

// Which env's builds use a committed default.pgo (kcl/schema.k PGO).
//
// PGO is opt-in per env, because a profile makes Go compile a binary's whole
// dependency graph for that binary alone. But a release is built once and
// promoted by digest, so the env a build is FOR is not the only one that runs
// it: release.yml builds for staging and promotes to prod. So an env that
// says nothing asks the project's other DEPLOYED envs, any of which its
// release may reach, and the build says whose answer it used. What was
// decided is recorded in the release (release.Release.PGO), so the deploy of
// a release built without PGO to an env that opts in says so (pgoPromotionNote).

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/release"
)

// pgoAutoFlag is what a build that uses a committed profile passes. It is Go's
// default, named on the command line so that a machine's GOFLAGS=-pgo=off
// cannot drop the profile from a release.
const pgoAutoFlag = "-pgo=auto"

// pgoOptIn is the line an env's Bundle opts in with.
const pgoOptIn = "pgo = forge.PGO {enabled = True}"

// buildPGO is the PGO of one build: what a binary that declares nothing gets,
// why, and each binary's own answer. The zero value changes no build.
type buildPGO struct {
	// On is what a binary that declares nothing builds with, and Reason why.
	On     bool
	Reason string
	// Notice is what to declare, when the build kept a profile only because
	// no deployed env declares the setting yet.
	Notice string
	// binaries are the env's Go binaries, by package.
	binaries map[string]binaryPGO
	// imageOff are the binaries the project Dockerfile builds without their
	// committed profile because the env does not opt in or turns PGO off,
	// sorted.
	imageOff []string
}

// binaryPGO is one binary's PGO in one build.
type binaryPGO struct {
	// profile is its committed profile's digest, "" when it has none.
	profile string
	// goFlag is the -pgo flag of its host `go build`, "" for none.
	goFlag string
	// goRecord and imageRecord are what the release records for a host
	// build and an in-image one (release.ImagePGO): the profile's digest,
	// release.PGOOff, or "" for a binary with no profile to use or skip.
	goRecord, imageRecord string
	// imageOff says a DockerBuild of it passes FORGE_PGO_<BIN>=off.
	imageOff bool
}

// envPGO is the env's own PGO, which its builds follow. A preview renders its
// parent's bundle and runs the parent's release, so the parent's opt-in is not
// the preview's: its own builds stay unprofiled.
func (e *KCLEntities) envPGO() *PGOConfig {
	if e.PGO == nil {
		return nil
	}
	own := *e.PGO
	own.OptIn = own.Enabled != nil && *own.Enabled
	if own.OptIn && e.Preview != nil {
		own.Enabled, own.OptIn = nil, false
	}
	return &own
}

// choice is what c itself says about using the committed profile: nil when it
// leaves it to the env.
func (c *PGOConfig) choice() *bool {
	switch {
	case c == nil:
		return nil
	case c.Enabled != nil && !*c.Enabled:
		return c.Enabled
	case c.OptIn:
		on := true
		return &on
	}
	return nil
}

// under is c with every field it leaves unset, or at the schema default,
// taken from the env's PGO. Services are the build's alone.
func (c *PGOConfig) under(env *PGOConfig) *PGOConfig {
	if env == nil {
		return c
	}
	var out PGOConfig
	if c != nil {
		out = *c
	}
	if out.choice() == nil {
		out.Enabled, out.OptIn = env.Enabled, env.OptIn
	}
	out.FromEnv = cmp.Or(out.FromEnv, env.FromEnv)
	if d, err := time.ParseDuration(out.Since); env.Since != "" && (out.Since == "" || err == nil && d == pgoDefaultSince) {
		out.Since = env.Since
	}
	if d, err := time.ParseDuration(out.MinWeight); env.MinWeight != "" && (out.MinWeight == "" || err == nil && d == pgoDefaultMinWeight) {
		out.MinWeight = env.MinWeight
	}
	return &out
}

// applyEnvPGO gives each GoBuild the env's PGO where it declares none, so the
// host launch, which sees one workload, builds it as `forge build` would.
func (e *KCLEntities) applyEnvPGO() {
	for i := range e.Workloads {
		if g := e.Workloads[i].GoBuild(); g != nil {
			g.PGO = g.PGO.under(e.envPGO())
		}
	}
}

// deployed reports whether a release may run in the env: it is persistent (no
// lifecycle, not a preview), and either it runs something off this machine or
// it runs nothing on it (a build-only or external env).
func (e *KCLEntities) deployed() bool {
	if !e.Persistent() {
		return false
	}
	if envIsShared(e) || len(e.WorkloadsOn(RuntimeExternal)) > 0 {
		return true
	}
	return len(e.WorkloadsOn(RuntimeHost)) == 0 && len(e.WorkloadsOn(RuntimeCluster)) == 0
}

// decidePGO answers for a binary of env that declares nothing. e is nil for a
// build that names no env: its output may ship anywhere, so it is answered as
// a deployed env that says nothing. siblings renders the project's other envs,
// and is called only when their answer matters.
func decidePGO(env string, e *KCLEntities, siblings func() []envRender) buildPGO {
	if e != nil {
		if own := e.envPGO().choice(); own != nil {
			if *own {
				return buildPGO{On: true, Reason: "env " + env + " opts in"}
			}
			return buildPGO{Reason: "env " + env + " turns it off"}
		}
		if !e.deployed() {
			return buildPGO{Reason: "env " + env + " does not opt in"}
		}
	}
	var in, unreadable []string
	declared := false
	for _, s := range siblings() {
		switch {
		case s.env == env:
		case s.err != nil || s.entities == nil:
			unreadable = append(unreadable, s.env)
		case !s.entities.deployed():
			// A dev env that turns PGO on to profile locally says
			// nothing about what ships.
		case s.entities.PGO != nil && s.entities.PGO.Enabled != nil:
			declared = true
			if *s.entities.PGO.Enabled {
				in = append(in, s.env)
			}
		}
	}
	switch {
	case len(in) == 1:
		return buildPGO{On: true, Reason: "env " + in[0] + " opts in"}
	case len(in) > 1:
		return buildPGO{On: true, Reason: "envs " + strings.Join(in, ", ") + " opt in"}
	case len(unreadable) > 0:
		// Never drop a profile on a guess.
		return buildPGO{On: true, Reason: "could not read whether " + strings.Join(unreadable, ", ") + " opts in"}
	case declared:
		return buildPGO{Reason: "no deployed env opts in"}
	}
	return buildPGO{
		On:     true,
		Reason: "no deployed env declares it, so the committed profile is used as before",
		Notice: "add `" + pgoOptIn + "` to the forge.Bundle of the env that serves production (deploy/kcl/<env>/main.k); `enabled = False` turns it off",
	}
}

// resolveBuildPGO decides the PGO of every Go binary a build for env compiles.
// e is the env's full declaration, nil for a build that names no env, whose
// one binary is project's.
func resolveBuildPGO(projectDir, env, project string, e *KCLEntities, siblings func() []envRender) buildPGO {
	bins, err := ResolvePGOBinaries(e)
	if err != nil {
		return buildPGO{} // the render refused such an env
	}
	if e == nil {
		pkg := normalizePGOPackage("./cmd/" + project)
		bins = []PGOBinary{{Package: pkg, PGO: PGOSettings{Enabled: true}}}
	}
	profiles := map[string]string{} // package -> the profile's digest
	for _, b := range bins {
		if d := pgoProfileDigest(projectDir, b.ProfilePath()); d != "" {
			profiles[b.Package] = d
		}
	}
	for _, pkg := range projectCmdBinaries(projectDir) {
		if d := pgoProfileDigest(projectDir, PGOBinary{Package: pkg}.ProfilePath()); d != "" {
			profiles[pkg] = d
		}
	}
	if len(profiles) == 0 {
		siblings = func() []envRender { return nil } // nothing to use or skip
	}
	p := decidePGO(env, e, siblings)
	if len(profiles) == 0 {
		p.Notice = ""
	}
	p.binaries = map[string]binaryPGO{}
	ambient, ambientSet := goexec.PGOFlag(goexec.Env())
	for _, b := range bins {
		p.binaries[b.Package] = binaryPGOFor(b.PGO.Choice, p.On, profiles[b.Package], ambient, ambientSet)
	}
	if !p.On {
		p.imageOff = imagePGOOff(projectDir, bins, profiles)
	}
	return p
}

// binaryPGOFor is one binary's PGO: choice is what its build or env declares,
// nil for the env's answer envOn. profile is its committed profile's digest,
// "" when it has none; ambient is the -pgo of the machine's GOFLAGS.
//
// A declared answer always reaches the command line. An undeclared one does
// only when there is a profile, and yields to a -pgo the user set. A build
// that uses the profile overrides the machine's -pgo=off, but not a profile
// the user names there.
func binaryPGOFor(choice *bool, envOn bool, profile, ambient string, ambientSet bool) binaryPGO {
	on := envOn
	if choice != nil {
		on = *choice
	}
	b := binaryPGO{profile: profile}
	effective := cmp.Or(ambient, "auto")
	if choice != nil || profile != "" {
		switch {
		case on && (!ambientSet || ambient == "off"):
			b.goFlag, effective = pgoAutoFlag, "auto"
		case !on && (!ambientSet || choice != nil):
			b.goFlag, effective = pgoOffFlag, "off"
		}
	}
	b.goRecord = pgoRecord(effective, profile)
	if on {
		b.imageRecord = pgoRecord("auto", profile)
	} else {
		b.imageRecord = pgoRecord("off", profile)
		b.imageOff = profile != ""
	}
	return b
}

// pgoRecord is what a release records for a binary built with -pgo=value and
// the committed profile whose digest is profile. A profile the user named is
// not the committed one, so nothing is recorded for it.
func pgoRecord(value, profile string) string {
	switch {
	case profile == "":
		return ""
	case value == "off":
		return release.PGOOff
	case value == "auto":
		return profile
	}
	return ""
}

// imagePGOOff is the project image's binaries that lose their committed
// profile when the env does not use them. The Dockerfile builds every
// cmd/<dir>, named by a workload or not. A binary whose build opts in keeps
// its profile, and so does one that shares its build arg with it.
func imagePGOOff(projectDir string, bins []PGOBinary, profiles map[string]string) []string {
	keep := map[string]bool{}
	for _, b := range bins {
		if b.PGO.Choice != nil && *b.PGO.Choice {
			keep[templates.PGOBuildArg(b.Dir())] = true
		}
	}
	var out []string
	for _, pkg := range projectCmdBinaries(projectDir) {
		if profiles[pkg] != "" && !keep[templates.PGOBuildArg(path.Base(pkg))] {
			out = append(out, pkg)
		}
	}
	return out
}

// pgoProfileDigest is the digest of the profile at rel, "" when there is none.
func pgoProfileDigest(projectDir, rel string) string {
	data, err := os.ReadFile(resolveProjectPath(projectDir, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// targets are ts, each with this build's PGO.
func (p buildPGO) targets(ts []goBuildTarget) []goBuildTarget {
	out := slices.Clone(ts)
	for i, t := range out {
		b := p.binaries[normalizePGOPackage(t.cmd)]
		out[i].pgoFlag, out[i].pgoRecord = b.goFlag, b.goRecord
		if v, set := userPGO(t.flags, t.env); set {
			out[i].pgoRecord = pgoRecord(v, b.profile)
		}
	}
	return out
}

// variantFlags are the flags a build variant of g compiles with: g's own,
// after this build's -pgo unless the variant or g sets one.
func (p buildPGO) variantFlags(g *GoBuild, v BuildVariant) []string {
	b := p.binaries[normalizePGOPackage(g.Cmd)]
	if b.goFlag == "" || userSetsPGO(g.Flags, v.EnvAtBuild) {
		return g.Flags
	}
	return append([]string{b.goFlag}, g.Flags...)
}

// dockerOff is the set of binaries d's image builds without their committed
// profile. One d declares off is in dockerPGODisabled too, profile or not.
func (p buildPGO) dockerOff(d *DockerBuild) map[string]bool {
	off := map[string]bool{}
	if isProjectDockerfile(d) {
		for _, pkg := range p.imageOff {
			off[pkg] = true
		}
	}
	for k := range d.PGO {
		if pkg := normalizePGOPackage(k); p.binaries[pkg].imageOff {
			off[pkg] = true
		}
	}
	return off
}

// dockerRecord is what a release records of the binaries d's image holds that
// a workload of the env runs or d names.
func (p buildPGO) dockerRecord(d *DockerBuild) map[string]string {
	out := map[string]string{}
	for pkg, b := range p.binaries {
		_, named := d.PGO[pkg]
		if b.imageRecord != "" && (named || isProjectDockerfile(d)) {
			out[pkg] = b.imageRecord
		}
	}
	return out
}

// resultsPGO is the profile record of the images results built, for a cut
// that records no per-image artifacts (a snapshot release).
func resultsPGO(results []buildResult) map[string]release.ImagePGO {
	var out map[string]release.ImagePGO
	for _, r := range results {
		pgo := r.pgo
		if len(r.goTargets) > 0 {
			pgo = projectPGORecord(r.goTargets)
		}
		if r.err != nil || r.repository == "" || len(pgo) == 0 {
			continue
		}
		if out == nil {
			out = map[string]release.ImagePGO{}
		}
		out[r.repository] = release.ImagePGO{Binaries: pgo}
	}
	return out
}

// projectPGORecord is what a release records of the project image's binaries.
func projectPGORecord(ts []goBuildTarget) map[string]string {
	out := map[string]string{}
	for _, t := range ts {
		if t.pgoRecord != "" {
			out[normalizePGOPackage(t.cmd)] = t.pgoRecord
		}
	}
	return out
}

// envPGOSiblings renders every env of the project, for decidePGO.
func envPGOSiblings(ctx context.Context, projectDir string) func() []envRender {
	return func() []envRender {
		envs, _ := ListCommittedEnvs(projectDir)
		return renderEnvsPure(ctx, projectDir, envs)
	}
}

// print writes the build's PGO decision, when there is a profile it is about.
func (p buildPGO) print(w io.Writer) {
	if p.Reason == "" || !p.hasProfile() {
		return
	}
	state := "off"
	if p.On {
		state = "on"
	}
	fmt.Fprintf(w, "[build]   PGO %s: %s\n", state, p.Reason)
	if p.Notice != "" {
		fmt.Fprintf(w, "[build]   PGO is becoming opt-in per env: %s\n", p.Notice)
	}
}

// hasProfile reports whether a binary of the build has a committed profile.
func (p buildPGO) hasProfile() bool {
	for _, b := range p.binaries {
		if b.profile != "" {
			return true
		}
	}
	return len(p.imageOff) > 0
}

// pgoPromotionNote is the warning a deploy of rel to env prints when env opts
// in to PGO and rel records binaries built without their profile: env would
// run without PGO, and nothing else says so. "" otherwise.
//
// A release that records nothing gets no warning. "Not recorded" is not "built
// without": an older forge cut it, none of its binaries had a profile, or its
// control plane does not store the record, and none of those is something the
// person deploying did or can fix.
func pgoPromotionNote(env string, e *KCLEntities, rel *release.Release) string {
	bins, err := ResolvePGOBinaries(e)
	if err != nil || rel == nil {
		return ""
	}
	wants := map[string]bool{}
	for _, b := range bins {
		wants[b.Package] = b.PGO.Choice != nil && *b.PGO.Choice
	}
	var without []string
	for _, image := range rel.PGO {
		for pkg, state := range image.Binaries {
			if state == release.PGOOff && wants[pkg] {
				without = append(without, pkg)
			}
		}
	}
	if len(without) == 0 {
		return ""
	}
	slices.Sort(without)
	return fmt.Sprintf("env %s opts in to PGO, but release %s was built without the profile of %s: %s will run without PGO. "+
		"The env it was built for turned PGO off, and a release is built once. To ship %s with PGO, build a release for it: "+
		"forge env build %s --release <version>, then forge env deploy %s <version>",
		env, rel.Version, strings.Join(slices.Compact(without), ", "), env, env, env, env)
}

// checkReleasePGO is pgoPromotionNote for the release version of a deploy. It
// never stops one: what it cannot read, the deploy's own checks report.
func checkReleasePGO(ctx context.Context, projectDir, env, version string, releases interface {
	Get(ctx context.Context, version string) (*release.Release, error)
}) string {
	rel, err := releases.Get(ctx, version)
	if err != nil || rel == nil || len(rel.PGO) == 0 {
		return ""
	}
	e, err := RenderKCL(ctx, projectDir, env)
	if err != nil || e == nil {
		return ""
	}
	return pgoPromotionNote(env, e, rel)
}
