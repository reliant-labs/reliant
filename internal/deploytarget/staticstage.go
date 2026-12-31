package deploytarget

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/frontenddeps"
	"github.com/reliant-labs/forge/internal/phasehook"
)

// This file owns the part of "ship a static frontend" that is the SAME
// whatever the target is: run the JS build with the environment's
// build-time env injected, assemble the build output plus any sibling
// pre-built directories into one staging tree honoring base_path, and
// write the environment's runtime config document into it last.
//
// It exists because FirebaseProvider had all of it inline, and the
// StaticSite provider needs it verbatim. Two copies would drift on the
// details that are easy to get subtly wrong and expensive to debug —
// which NODE_ENV each phase runs under, that the runtime config document
// is written AFTER the copies so a dev config.js baked into the bundle
// cannot ship to prod, and that base_path and bundle dests normalize the
// same way. Both providers now build a StagePlan and hand it to
// runStagePlan; anything target-specific hangs off the plan, not inside
// it.
//
// The seam is deliberately a PLAN plus two functions over it rather than
// an interface: there are two implementations, they substitute for
// nothing, and a plan a dry-run can print without side effects is the
// property both providers actually need.

// BundleDirSpec is one extra pre-built static directory assembled into a
// site alongside the frontend's own build output. Dest empty means the
// site root. Target-neutral: Firebase Hosting and a GCS static site
// assemble bundles identically.
type BundleDirSpec struct {
	Src  string
	Dest string
}

// StageInput is everything the shared build-and-assemble step needs,
// with no target-specific field on it. Both FirebaseFrontend and
// StaticSiteFrontend project onto this.
type StageInput struct {
	// Name is the forge frontend name (logging, error prefixes, and the
	// default staging directory name).
	Name string

	// Path is the frontend source dir — where install and build run.
	// Relative paths resolve against ProjectDir.
	Path string

	// DevRunner is "npm" (default) | "pnpm" | "yarn"; selects the
	// install command. The build command is `npm run build` unless BuildCmd
	// names one.
	DevRunner string

	// BuildCmd is the frontend's declared build argv (forge.Frontend
	// build_cmd); nil means `npm run build`. See frontendBuildCmds.
	BuildCmd []string

	// Static marks a forge.Frontend of type "static": with no BuildCmd and
	// no package.json its directory is already the site, so nothing is
	// installed or built and public_dir is published as it is.
	Static bool

	// BuildEnv is the build-time env injected into the build process
	// (NEXT_PUBLIC_* / VITE_*), layered over NODE_ENV=production.
	BuildEnv map[string]string

	// PublicDir is the build output directory, relative to Path.
	PublicDir string

	// BasePath is the sub-path under the site root to mount PublicDir
	// under ("/admin"). Empty means the site root.
	BasePath string

	// Bundle is the extra pre-built static dirs to assemble into the
	// same tree. Src resolves against ProjectDir.
	Bundle []BundleDirSpec

	// RuntimeConfigJS is this ENVIRONMENT's rendered runtime config
	// document. Written into the assembled tree AFTER every copy, which
	// is what makes promotion real: the built bundle is
	// environment-agnostic and this one file is the only part of the
	// artifact that differs between environments. Empty means the
	// frontend declares no typed config and nothing is written.
	RuntimeConfigJS string

	// StripRuntimeConfig deletes <basePath>/config.js from the assembled
	// tree instead of writing one: the environment-agnostic artifact a
	// hosted release ships. See StaticSiteFrontend.StripRuntimeConfig.
	StripRuntimeConfig bool

	// WellKnown are files written under the HOST ROOT's .well-known/, by
	// file name, after every copy (never under BasePath: the platforms fetch
	// them from the root). Per-environment, like RuntimeConfigJS: a mobile
	// app's association files. See WellKnownContentType.
	WellKnown map[string]string

	// ProjectDir is the project root that Path and Bundle[].Src resolve
	// against. Empty means the current working directory.
	ProjectDir string

	// StagingRoot overrides where the assembled tree is written. Empty
	// means a temp dir under os.TempDir().
	StagingRoot string

	// Project is the forge project name, recorded in the source map manifest.
	Project string

	// VersionEnvVar is the framework-scoped variable the bundle reads its
	// service.version from (NEXT_PUBLIC_APP_VERSION / VITE_APP_VERSION).
	// forge sets it to the build id unless BuildEnv already sets it. Empty
	// means the frontend has no such variable and no id is injected.
	VersionEnvVar string

	// Sourcemaps is "publish" (default: maps leave the served tree for a
	// sidecar), "public" (maps are served) or "off" (maps are dropped).
	Sourcemaps string
}

// StagePlan is the resolved, side-effect-free description of one
// frontend's build-and-assemble. It is computed first so --dry-run can
// print it without touching the filesystem or shelling out, and the real
// path executes against the same plan.
type StagePlan struct {
	Name        string
	FrontendDir string // absolute frontend source dir
	InstallCmd  []string
	// LockWarning says that package.json and the lockfile disagree, "" when
	// they don't. See frontendLockWarning.
	LockWarning string
	BuildCmd    []string
	BuildEnv    map[string]string
	StagingDir  string // absolute assembled public root

	// Copies is the ordered list of (absoluteSrc → relativeDestUnderStaging)
	// the assembler performs. The first entry is always the frontend's own
	// public_dir (mounted under base_path); the rest are bundle dirs.
	Copies []stageCopy

	// RuntimeConfigJS is the environment's runtime config document, and
	// RuntimeConfigRel is where it lands relative to the staging root —
	// inside the base-path subtree, because that is where the document
	// head's <script src="<basePath>/config.js"> resolves it. Empty
	// RuntimeConfigJS means no document is written.
	RuntimeConfigJS  string
	RuntimeConfigRel string
	// StripRuntimeConfig removes RuntimeConfigRel from the tree after the
	// copies rather than writing it.
	StripRuntimeConfig bool

	// WellKnown is StageInput.WellKnown, written to
	// <staging>/.well-known/<name> after the copies.
	WellKnown map[string]string

	// Project, VersionEnvVar, Sourcemaps and BasePath are the StageInput
	// fields the build-identity and source map steps need. Sourcemaps is
	// already resolved (never empty).
	Project       string
	VersionEnvVar string
	Sourcemaps    string
	BasePath      string

	// BuildID is the build's identity, set by runStagePlan before the build
	// runs. Empty in a plan that has not run (a dry-run) or has no
	// VersionEnvVar.
	BuildID string
}

// StageResult is what a stage run learned that the plan could not know.
type StageResult struct {
	// BuildID is injected into the bundle as service.version and keys the
	// source maps. Empty when the frontend has no version variable.
	BuildID string
	// SourcemapsDir is the sidecar holding the extracted maps and
	// manifest.json; empty when none were extracted.
	SourcemapsDir string
	// Sourcemaps is how many maps were extracted.
	Sourcemaps int
}

type stageCopy struct {
	// Src is the absolute source directory.
	Src string
	// DestRel is the destination path RELATIVE to the staging root
	// (".", "admin", "docs/v2"). "." means the staging root.
	DestRel string
	// Label identifies the source in plan output ("public_dir" / a
	// bundle src).
	Label string
}

// buildStagePlan resolves a StageInput into its StagePlan. Pure aside
// from path resolution (filepath.Abs) — no build, no copy, no network.
func buildStagePlan(in StageInput) (StagePlan, error) {
	projDir := in.ProjectDir
	if projDir == "" {
		projDir = "."
	}
	projDir, err := filepath.Abs(projDir)
	if err != nil {
		return StagePlan{}, fmt.Errorf("%s: resolve project dir: %w", in.Name, err)
	}

	frontendDir := in.Path
	if !filepath.IsAbs(frontendDir) {
		frontendDir = filepath.Join(projDir, in.Path)
	}

	staging := in.StagingRoot
	if staging == "" {
		staging = filepath.Join(os.TempDir(), "forge-static-"+in.Name)
	}
	staging, err = filepath.Abs(staging)
	if err != nil {
		return StagePlan{}, fmt.Errorf("%s: resolve staging dir: %w", in.Name, err)
	}

	// public_dir resolves against the frontend source dir.
	publicSrc := in.PublicDir
	if !filepath.IsAbs(publicSrc) {
		publicSrc = filepath.Join(frontendDir, in.PublicDir)
	}

	copies := []stageCopy{{
		Src:     publicSrc,
		DestRel: basePathToDestRel(in.BasePath),
		Label:   "public_dir",
	}}
	for _, b := range in.Bundle {
		src := b.Src
		if !filepath.IsAbs(src) {
			src = filepath.Join(projDir, b.Src)
		}
		copies = append(copies, stageCopy{
			Src:     src,
			DestRel: cleanDestRel(b.Dest),
			Label:   "bundle:" + b.Src,
		})
	}

	if in.StripRuntimeConfig && in.RuntimeConfigJS != "" {
		return StagePlan{}, fmt.Errorf("%s: a runtime config document cannot be both written and stripped", in.Name)
	}
	sourcemaps, err := resolveSourcemapsMode(in.Sourcemaps)
	if err != nil {
		return StagePlan{}, fmt.Errorf("%s: %w", in.Name, err)
	}
	runtimeConfigRel := ""
	if in.RuntimeConfigJS != "" || in.StripRuntimeConfig {
		runtimeConfigRel = filepath.Join(basePathToDestRel(in.BasePath), FrontendConfigJSName)
	}

	installCmd, buildCmd := frontendBuildCmds(frontendDir, in.DevRunner, in.BuildCmd, in.Static)
	return StagePlan{
		Name:               in.Name,
		FrontendDir:        frontendDir,
		InstallCmd:         installCmd,
		LockWarning:        frontendLockWarning(in.Name, frontendDir, in.DevRunner, installCmd),
		BuildCmd:           buildCmd,
		BuildEnv:           in.BuildEnv,
		StagingDir:         staging,
		Copies:             copies,
		RuntimeConfigJS:    in.RuntimeConfigJS,
		RuntimeConfigRel:   runtimeConfigRel,
		StripRuntimeConfig: in.StripRuntimeConfig,
		WellKnown:          in.WellKnown,
		Project:            in.Project,
		VersionEnvVar:      in.VersionEnvVar,
		Sourcemaps:         sourcemaps,
		BasePath:           in.BasePath,
	}, nil
}

// runStagePlan executes a StagePlan: derive the build id, install, build,
// then assemble the staging tree. After it returns nil, plan.StagingDir holds
// the complete artifact any target can publish, with no source map in it; the
// maps are in the result's SourcemapsDir.
func runStagePlan(ctx context.Context, runner commandRunner, plan StagePlan) (StageResult, error) {
	buildEnv, err := withBuildIdentity(&plan)
	if err != nil {
		return StageResult{}, fmt.Errorf("%s: %w", plan.Name, err)
	}
	printLockWarning(os.Stderr, plan.LockWarning)
	if err := runFrontendBuild(ctx, runner, plan.Name, plan.FrontendDir, plan.InstallCmd, plan.BuildCmd, buildEnv); err != nil {
		return StageResult{}, err
	}
	_, assemble := phasehook.Start(ctx, "assemble")
	assemble.Target(plan.Name)
	err = assembleStaging(plan)
	if err == nil {
		assemble.Add(phasehook.Files, countFiles(plan.StagingDir))
	}
	assemble.End(err)
	if err != nil {
		return StageResult{}, fmt.Errorf("%s: assemble: %w", plan.Name, err)
	}
	res := StageResult{BuildID: plan.BuildID}
	// Every mode but off files its maps: publish moves them out of the served
	// tree, public copies them (and serves the originals).
	_, extract := phasehook.Start(ctx, "sourcemaps-extract")
	extract.Target(plan.Name)
	n, err := extractSourcemaps(plan)
	extract.Add(phasehook.Maps, int64(n))
	extract.End(err)
	if err != nil {
		return StageResult{}, fmt.Errorf("%s: extract source maps: %w", plan.Name, err)
	}
	res.Sourcemaps = n
	if n > 0 && plan.Sourcemaps != SourcemapsOff {
		res.SourcemapsDir = SourcemapsDir(plan.StagingDir)
	}
	if err := guardNoSourceMaps(plan.StagingDir, plan.Sourcemaps); err != nil {
		return StageResult{}, fmt.Errorf("%s: %w", plan.Name, err)
	}
	return res, nil
}

// countFiles is how many regular files are under dir; 0 when it cannot be read.
func countFiles(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			n++
		}
		return nil
	})
	return n
}

// withBuildIdentity records the build id on the plan and returns the env the
// build runs with: the plan's env plus the id (as the frontend's version
// variable, unless the project set one) and the switch that asks the bundler
// for source maps.
func withBuildIdentity(plan *StagePlan) (map[string]string, error) {
	env := make(map[string]string, len(plan.BuildEnv)+2)
	for k, v := range plan.BuildEnv {
		env[k] = v
	}
	if plan.VersionEnvVar != "" {
		id, err := computeBuildID(plan.FrontendDir, plan.VersionEnvVar, env)
		if err != nil {
			return nil, err
		}
		plan.BuildID = id
		env[plan.VersionEnvVar] = id
	}
	if plan.Sourcemaps == SourcemapsOff {
		env[SourcemapsEnvVar] = "0"
	} else {
		env[SourcemapsEnvVar] = "1"
	}
	return env, nil
}

// assembleStaging realises plan.Copies into a fresh staging tree. It
// removes any prior staging dir first so a re-deploy doesn't inherit
// stale files, then copies each source into its destination under the
// staging root.
func assembleStaging(plan StagePlan) error {
	if err := os.RemoveAll(plan.StagingDir); err != nil {
		return fmt.Errorf("clean staging: %w", err)
	}
	if err := os.MkdirAll(plan.StagingDir, 0o755); err != nil {
		return fmt.Errorf("create staging: %w", err)
	}
	for _, c := range plan.Copies {
		dst := plan.StagingDir
		if c.DestRel != "." {
			dst = filepath.Join(plan.StagingDir, c.DestRel)
		}
		if _, err := os.Stat(c.Src); err != nil {
			return fmt.Errorf("source %s (%s): %w", c.Src, c.Label, err)
		}
		copyFn := copyDir
		if c.Label == "public_dir" && filepath.Clean(c.Src) == filepath.Clean(plan.FrontendDir) {
			// The frontend publishes its own directory (a folder of HTML,
			// public_dir "."): forge's files and the repository's own never go.
			copyFn = copySiteSourceDir
		}
		if err := copyFn(c.Src, dst); err != nil {
			return fmt.Errorf("copy %s -> %s: %w", c.Src, dst, err)
		}
	}

	// The environment's runtime config document, written LAST — after
	// every copy — so it overwrites any config.js that travelled inside
	// the built bundle (the dev copy `forge generate` checks in, which is
	// under the frontend's static-asset root and therefore gets built into
	// public_dir). Writing it before the copies would let dev's values
	// silently ship to production.
	//
	// This is the step that makes promotion real: the bundle is
	// environment-agnostic, and this one file is the only part of the
	// deployed artifact that differs between environments.
	if plan.StripRuntimeConfig {
		dst := filepath.Join(plan.StagingDir, plan.RuntimeConfigRel)
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("strip runtime config %s: %w", dst, err)
		}
	}
	if plan.RuntimeConfigJS != "" {
		dst := filepath.Join(plan.StagingDir, plan.RuntimeConfigRel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("create runtime config dir: %w", err)
		}
		if err := atomicfile.WriteFile(dst, []byte(plan.RuntimeConfigJS), 0o644); err != nil {
			return fmt.Errorf("write runtime config %s: %w", dst, err)
		}
	}
	return writeWellKnown(plan.StagingDir, plan.WellKnown)
}

// printStagePlanBuild renders the build-and-assemble half of a dry-run
// plan. Each provider prints its own target-specific lines after this.
func printStagePlanBuild(w io.Writer, plan StagePlan) {
	_, _ = fmt.Fprintf(w, "    build dir:    %s\n", plan.FrontendDir)
	_, _ = fmt.Fprintf(w, "    [DRY-RUN] would exec: %s\n", planCmd(plan.InstallCmd))
	printLockWarning(w, plan.LockWarning)
	if len(plan.BuildEnv) > 0 {
		_, _ = fmt.Fprintf(w, "    build env:    %s\n", formatBuildEnv(plan.BuildEnv))
	}
	_, _ = fmt.Fprintf(w, "    [DRY-RUN] would exec: %s (NODE_ENV=production)\n", planCmd(plan.BuildCmd))
	_, _ = fmt.Fprintf(w, "    assemble into %s:\n", plan.StagingDir)
	for _, c := range plan.Copies {
		mount := "/"
		if c.DestRel != "." {
			mount = "/" + c.DestRel
		}
		_, _ = fmt.Fprintf(w, "      %-18s -> %s   (%s)\n", c.Src, mount, c.Label)
	}
	switch plan.Sourcemaps {
	case SourcemapsPublic:
		_, _ = fmt.Fprintf(w, "    source maps:  served publicly (sourcemaps = %q), and copied to %s to be filed\n", SourcemapsPublic, SourcemapsDir(plan.StagingDir))
	case SourcemapsOff:
		_, _ = fmt.Fprintf(w, "    source maps:  dropped (sourcemaps = %q)\n", SourcemapsOff)
	default:
		_, _ = fmt.Fprintf(w, "    source maps:  moved to %s, never served\n", SourcemapsDir(plan.StagingDir))
	}
	if plan.VersionEnvVar != "" {
		_, _ = fmt.Fprintf(w, "    build id:     injected as %s (content hash of source + build env, unless the env sets it)\n", plan.VersionEnvVar)
	}
	if plan.StripRuntimeConfig {
		_, _ = fmt.Fprintf(w, "      %-18s -> /%s   (removed: the control plane writes it per environment)\n",
			"<none>", filepath.ToSlash(plan.RuntimeConfigRel))
	}
	if plan.RuntimeConfigJS != "" {
		_, _ = fmt.Fprintf(w, "      %-18s -> /%s   (runtime config for this environment)\n",
			"<rendered KCL>", filepath.ToSlash(plan.RuntimeConfigRel))
	}
	for _, name := range sortedWellKnownNames(plan.WellKnown) {
		_, _ = fmt.Fprintf(w, "      %-18s -> /%s/%s   (app association file for this environment)\n",
			"<rendered KCL>", WellKnownDir, name)
	}
}

// runFrontendBuild runs the install + build phase for a frontend in
// frontendDir. The two phases get DELIBERATELY DIFFERENT env:
//
//   - INSTALL runs under NODE_ENV=development (installEnv) so the package
//     manager pulls the FULL dependency set, devDependencies included.
//     The build toolchain (typescript, bundlers, next's config loader)
//     lives in devDependencies — under NODE_ENV=production, `npm install`
//     SKIPS them and the subsequent build dies with "Cannot find module
//     'typescript'" (Next.js needs typescript to load next.config.ts).
//     The frontend's inline env_vars are NOT injected here: they're
//     build-time values (NEXT_PUBLIC_* / VITE_*), irrelevant to install.
//   - BUILD runs under NODE_ENV=production with the inline env_vars
//     layered on (buildTimeEnv), so the static-export path (Next.js
//     `output: "export"` gated on NODE_ENV) and Vite's production mode
//     both engage and NEXT_PUBLIC_*/VITE_* are baked in.
//
// Shared by every static-frontend path — Firebase deploy, StaticSite
// deploy, and build-only — so they can never drift on install command,
// build command, or env semantics.
//
// A nil installCmd or buildCmd skips that phase: a site with no package.json
// installs nothing, and a folder that is already the site builds nothing.
func runFrontendBuild(ctx context.Context, runner commandRunner, name, frontendDir string, installCmd, buildCmd []string, extraEnv map[string]string) error {
	if len(installCmd) > 0 {
		installCtx, install := phasehook.Start(ctx, "frontend-install")
		install.Target(name)
		err := runInDir(installCtx, runner, frontendDir, installEnv(), installCmd)
		install.End(err)
		if err != nil {
			return fmt.Errorf("frontend %s: install: %w", name, err)
		}
	}
	if len(buildCmd) == 0 {
		return nil
	}
	buildCtx, build := phasehook.Start(ctx, "frontend-build")
	build.Target(name)
	err := runInDir(buildCtx, runner, frontendDir, buildTimeEnv(extraEnv), buildCmd)
	build.End(err)
	if err != nil {
		return fmt.Errorf("frontend %s: build: %w", name, err)
	}
	return nil
}

// installEnv is the env overlay for the dependency-install phase. It
// forces NODE_ENV=development so devDependencies are installed even when
// the ambient/inherited NODE_ENV is "production" (the package manager
// skips devDeps under production). Set explicitly rather than left empty:
// runInDir inherits the parent process env when the overlay is empty, so
// an inherited NODE_ENV=production would otherwise leak through and strip
// the build toolchain (typescript, bundlers) the build phase needs.
//
// It also silences npm's audit, funding and update notices: they are advice for
// the app's author, not part of a deploy, and they bury the lines that matter.
// Install errors are unaffected.
func installEnv() map[string]string {
	return map[string]string{
		"NODE_ENV":                   "development",
		"npm_config_audit":           "false",
		"npm_config_fund":            "false",
		"npm_config_update_notifier": "false",
	}
}

// buildTimeEnv layers a frontend's inline env_vars over a forced
// NODE_ENV=production. Extracted so every build path produces
// byte-identical build env.
func buildTimeEnv(extraEnv map[string]string) map[string]string {
	env := map[string]string{"NODE_ENV": "production"}
	for k, v := range extraEnv {
		env[k] = v
	}
	return env
}

// frontendInstallCmd returns the dependency-install command for the
// frontend in frontendDir. The package manager is the one that owns the
// frontend — its lockfile, else package.json's packageManager pin, else the
// declared dev runner (frontenddeps.PackageManager) — never the dev runner
// alone: a scaffolded frontend pins pnpm and declares no runner, and an
// `npm install` over the pnpm node_modules tree `forge project new` wrote
// crashes npm's arborist ("Cannot read properties of null (reading
// 'matches')"). A manager missing from PATH runs through corepack or
// `npm exec` (frontenddeps.ExecArgv), as every other forge install does.
func frontendInstallCmd(frontendDir, devRunner string) []string {
	argv := frontenddeps.DeployInstallArgv(frontendDir, devRunner)
	return frontenddeps.ExecArgv(frontendDir, argv[0], argv[1:]...)
}

// frontendLockWarning is what a deploy says when it is about to install
// versions the frontend's lockfile does not record, because its package.json
// asks for others: which ones, and how to repair it. "" when the two agree,
// when nothing is installed, and when they can't be compared offline (no
// lockfile, yarn, npm's oldest format), which the install itself settles.
func frontendLockWarning(name, frontendDir, devRunner string, installCmd []string) string {
	if len(installCmd) == 0 {
		return ""
	}
	drift, err := frontenddeps.DeployLockDrift(frontendDir, devRunner)
	if err != nil || drift == nil {
		return ""
	}
	return fmt.Sprintf("%s: warning: package.json and %s disagree, so this deploy installs versions the lockfile doesn't record, "+
		"and a later deploy of the same commit may install others: %s\n    fix: refresh the lockfile and commit it: %s",
		name, drift.Lock.File, strings.Join(drift.Details, "; "), frontenddeps.LockRefreshCommand(drift.Lock, frontendDir))
}

func printLockWarning(w io.Writer, warning string) {
	if warning != "" {
		_, _ = fmt.Fprintf(w, "  %s\n", warning)
	}
}

// frontendBuildCmds are a frontend's install and build argvs. Default: the
// package manager's install, then `npm run build`. A declared build argv
// replaces the build, and the install then runs only where there is a
// package.json to install from (a Hugo site has none). A static frontend
// with neither a declared build nor a package.json is a folder that is
// already the site: nothing is installed or built.
func frontendBuildCmds(frontendDir, devRunner string, declared []string, static bool) (install, build []string) {
	_, err := os.Stat(filepath.Join(frontendDir, "package.json"))
	hasManifest := err == nil
	switch {
	case len(declared) > 0:
		if hasManifest {
			install = frontendInstallCmd(frontendDir, devRunner)
		}
		return install, slices.Clone(declared)
	case static && !hasManifest:
		return nil, nil
	}
	return frontendInstallCmd(frontendDir, devRunner), []string{"npm", "run", "build"}
}

// planCmd is a plan's argv for a person: "(none)" for a skipped phase.
func planCmd(argv []string) string {
	if len(argv) == 0 {
		return "(none)"
	}
	return strings.Join(argv, " ")
}

// basePathToDestRel maps a frontend base_path ("/admin", "") to the
// staging-relative destination ("admin", "."). A root mount (empty
// base_path) lands at the staging root.
func basePathToDestRel(basePath string) string {
	return cleanDestRel(basePath)
}

// cleanDestRel normalises a dest path (base_path or bundle.dest) into a
// staging-relative directory: leading/trailing slashes stripped, empty
// becomes ".". Defends against absolute / "./" / trailing-slash inputs
// so the assembled layout is predictable.
func cleanDestRel(dest string) string {
	d := strings.Trim(strings.TrimSpace(dest), "/")
	d = filepath.Clean(d)
	if d == "" || d == "." || d == "/" {
		return "."
	}
	return d
}

// stagingDigest is the content-addressed identity of an assembled
// staging tree: sha256 over every file's staging-relative slash-path and
// bytes, in sorted path order. Returned as a 12-hex-char short digest —
// long enough that a collision across one project's releases is not a
// practical concern, short enough to read in a bucket listing.
//
// This is the static-site analogue of an image digest, and it is what
// makes promotion mean the same thing on both halves of a project:
// promoting re-points an environment at an EXISTING digest's archived
// bytes rather than rebuilding and hoping the output matches. Two builds
// of the same source with the same build env produce the same digest, so
// a redeploy of unchanged content is recognisable as a no-op rather than
// churning a new archive.
//
// The environment's runtime config document participates in the digest
// like any other file, which is correct and deliberate: two environments
// running the same bundle with different configuration are genuinely
// different artifacts, and conflating them would let a promotion ship
// staging's API URL to prod.
func stagingDigest(stagingDir string) (string, error) {
	type entry struct {
		rel  string
		path string
	}
	var entries []entry
	err := filepath.Walk(stagingDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(stagingDir, path)
		if rerr != nil {
			return rerr
		}
		entries = append(entries, entry{rel: filepath.ToSlash(rel), path: path})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("digest staging tree: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })

	h := sha256.New()
	for _, e := range entries {
		// Length-prefix the path so ("ab","c") and ("a","bc") cannot
		// hash the same.
		_, _ = fmt.Fprintf(h, "%d:%s\n", len(e.rel), e.rel)
		f, oerr := os.Open(e.path)
		if oerr != nil {
			return "", fmt.Errorf("digest %s: %w", e.rel, oerr)
		}
		if _, cerr := io.Copy(h, f); cerr != nil {
			_ = f.Close()
			return "", fmt.Errorf("digest %s: %w", e.rel, cerr)
		}
		_ = f.Close()
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}

// runInDir runs argv directly (no shell) in dir with an optional env overlay.
func runInDir(ctx context.Context, runner commandRunner, dir string, env map[string]string, argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	return runner.RunInDir(ctx, dir, env, argv[0], argv[1:]...)
}

// copyDir recursively copies src into dst, creating dst (and parents).
// Plain file copy — symlinks are dereferenced (static export output is
// regular files). Sufficient for assembling a static hosting tree.
// siteSourceSkipTop are top-level entries of a frontend directory that is
// published as it is (public_dir ".") and must not be: forge's declarations
// and secrets, installed dependencies, and the instruction files a coding
// agent keeps at a repository's root.
var siteSourceSkipTop = map[string]bool{
	"deploy": true, "secrets": true, "forge.yaml": true, "node_modules": true,
	"AGENTS.md": true, "CLAUDE.md": true, "GEMINI.md": true, "RELIANT.md": true,
}

// copySiteSourceDir is copyDir for a frontend directory that IS the site. It
// leaves out every hidden file and directory (.git, .forge, .env*, .github)
// except .well-known, which a site serves, and siteSourceSkipTop at the top.
func copySiteSourceDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, path)
		if rerr != nil {
			return rerr
		}
		if rel != "." {
			name := info.Name()
			skip := (strings.HasPrefix(name, ".") && name != ".well-known") ||
				(!strings.Contains(filepath.ToSlash(rel), "/") && siteSourceSkipTop[name])
			if skip {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		// Never dereference source symlinks: an innocuous public name may
		// point at an excluded secret or outside the site entirely.
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("site source %s: symlinks are not supported", rel)
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target, info.Mode())
	})
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, path)
		if rerr != nil {
			return rerr
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target, info.Mode())
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// formatBuildEnv renders the build-time env map as a stable, sorted
// KEY=VALUE list for the dry-run plan.
func formatBuildEnv(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+env[k])
	}
	return strings.Join(parts, " ")
}

// reportStageResult prints the one line a deploy owes about build identity and
// source maps, so "where did my maps go" has an answer in the log.
func reportStageResult(kind, name string, res StageResult) {
	if res.BuildID != "" {
		fmt.Printf("  [%s] %s: build id %s\n", kind, name, res.BuildID)
	}
	if res.SourcemapsDir != "" {
		fmt.Printf("  [%s] %s: %d source map(s) kept out of the served tree: %s\n", kind, name, res.Sourcemaps, res.SourcemapsDir)
	}
}
