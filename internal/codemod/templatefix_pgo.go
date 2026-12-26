package codemod

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/releasekey"
	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_pgo.go — the prod env's PGO opt-in, in a project that commits a
// CPU profile. PGO became a setting of the env (kcl/schema.k Bundle.pgo). Until
// a deployed env declares it, builds for a deployed env keep using a committed
// default.pgo and say so; this declares it, so the choice is on the record.

const pgoOptInLine = "pgo = forge.PGO {enabled = True}"

func init() {
	registerTemplateFix(templateFix{
		name:    "pgo-prod-opt-in",
		version: releasekey.Next,
		short:   "Opt the prod env in to profile-guided builds where the project commits a default.pgo",
		long: `Declare 'pgo = forge.PGO {enabled = True}' on prod's forge.Bundle.

Whether a build uses a committed cmd/<bin>/default.pgo is now the env's
setting. Dev runs, tests, lint and preview builds no longer use one, because a
profile makes Go compile nearly every dependency a second time. A build for a
deployed env uses it when that env, or another deployed env its release may be
promoted to, opts in. While no deployed env declares the setting, their builds
keep the profile and print a line saying what to add.

This adds the line to deploy/kcl/prod/main.k (or production) in a project with
a cmd/<bin>/default.pgo. A project whose KCL already opts an env in is left
alone, and a main.k that does not build its forge.Bundle in place is listed
with the line to add.`,
		candidates: pgoOptInCandidates,
		ready:      templateContains(templates.DeployTemplates(), "kcl/cloud/main.k.tmpl", pgoOptInLine),
		rewrite:    rewritePGOOptIn,
	})
	registerTemplateFix(templateFix{
		name:    "taskfile-build-pgo-off",
		version: releasekey.Next,
		short:   "Stop task build compiling nearly every dependency twice where a default.pgo is committed",
		long: `Pass -pgo=off to the 'go build ./...' of the scaffolded task build.

That build covers every package and keeps no binary, so a committed
cmd/<bin>/default.pgo gains it nothing and makes Go compile nearly every
dependency a second time.

This rewrites that one line of Taskfile.yml, exactly as forge scaffolded it, in
a project with a cmd/<bin>/default.pgo. A line you changed is left alone, and so
is every build that writes a binary.`,
		candidates: func(dir string) ([]string, error) {
			if !commitsPGOProfile(dir) {
				return nil, nil
			}
			return globCandidates("Taskfile.yml")(dir)
		},
		ready:   templateContains(templates.ProjectTemplates(), "Taskfile.yml.tmpl", "go build -trimpath -buildvcs=true -pgo=off "),
		tier2:   true,
		rewrite: rewriteTaskfileBuildPGOOff,
	})
}

// commitsPGOProfile reports whether a Go binary of the project has a profile.
func commitsPGOProfile(dir string) bool {
	profiles, _ := filepath.Glob(filepath.Join(dir, "cmd", "*", "default.pgo"))
	return len(profiles) > 0
}

// taskfileCheckBuild matches the scaffolded task build's go build line, with
// and without the dev link flags a later forge added.
var taskfileCheckBuild = regexp.MustCompile(`(?m)^( +- go build -trimpath -buildvcs=true )((?:\{\{\.DEV_LDFLAGS\}\} )?\./\.\.\.)$`)

func rewriteTaskfileBuildPGOOff(_ string, src []byte) (out []byte, note, next string) {
	if !taskfileCheckBuild.Match(src) {
		return nil, "", ""
	}
	return taskfileCheckBuild.ReplaceAll(src, []byte("${1}-pgo=off ${2}")), "task build passes -pgo=off: it keeps no binary", ""
}

// pgoDeclared matches a PGO that says whether it is on.
var pgoDeclared = regexp.MustCompile(`forge\.PGO\s*\{[^}]*\benabled\s*[=:]\s*True`)

// pgoOptInCandidates is prod's main.k, when the project commits a profile and
// none of its KCL opts an env in. Any .k file counts, since a Bundle may be
// built by a helper the envs share.
func pgoOptInCandidates(dir string) ([]string, error) {
	if !commitsPGOProfile(dir) {
		return nil, nil
	}
	for _, pattern := range []string{"*.k", "*/*.k", "*/*/*.k"} {
		files, err := filepath.Glob(filepath.Join(dir, "deploy", "kcl", filepath.FromSlash(pattern)))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if src, err := os.ReadFile(f); err == nil && pgoDeclared.Match(kclWithoutComments(src)) {
				return nil, nil
			}
		}
	}
	return globCandidates("deploy/kcl/prod/main.k", "deploy/kcl/production/main.k")(dir)
}

// kclComment matches a whole-line KCL comment.
var kclComment = regexp.MustCompile(`(?m)^[ \t]*#.*$`)

func kclWithoutComments(src []byte) []byte { return kclComment.ReplaceAll(src, nil) }

// bundleProject matches the opening of a Bundle built in place, through its
// project line: the shape every scaffolded main.k has.
var bundleProject = regexp.MustCompile(`(?m)^[^#\n]*\bforge\.Bundle \{\n([ \t]+)project = .*\n`)

// bundlePGO matches a line that sets the Bundle's or a build's pgo.
var bundlePGO = regexp.MustCompile(`(?m)^[ \t]+pgo[ \t]*[=:]`)

func rewritePGOOptIn(_ string, src []byte) (out []byte, note, next string) {
	if bundlePGO.Match(src) {
		return nil, "", "" // it says something about PGO already
	}
	at := bundleProject.FindAllSubmatchIndex(src, -1)
	if len(at) != 1 {
		return nil, "", "add `" + pgoOptInLine + "` to this env's forge.Bundle, so its builds keep using the committed cmd/<bin>/default.pgo (`enabled = False` turns PGO off)"
	}
	end, indent := at[0][1], string(src[at[0][2]:at[0][3]])
	block := indent + strings.Join([]string{
		"# Builds for this env use each Go binary's committed CPU profile",
		"# (cmd/<bin>/default.pgo). Opt-in per env: forge skill load observability/profiles.",
		pgoOptInLine,
	}, "\n"+indent) + "\n"
	return []byte(string(src[:end]) + block + string(src[end:])), "opted in to profile-guided builds", ""
}
