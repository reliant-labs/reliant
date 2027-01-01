// Copyright (c) 2025 Reliant Labs
package main

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

// The mobile lane's import graph. Unlike the web graph it is not confined to
// one directory: it starts at every module of frontends/mobile/ and follows
// imports wherever they lead in the repository (packages/app-core, sdk/ts,
// a web fixture), so a new shared import is covered without a list to update.
// Imports are the only edges: a Jest file that read a repository file by path
// would not be selected by a change to it.

const mobileDir = "frontends/mobile/"

// mobileSpecifier is webSpecifier with the aliases of the native app
// (frontends/mobile/tsconfig.json paths, and the SDK source's "#gen/").
var mobileSpecifier = regexp.MustCompile(`["'` + "`" + `]((?:\.{1,2}(?:/[^"'` + "`" + `\s]*)?|(?:@/|#gen/)[^"'` + "`" + `\s]*|@reliantlabs/(?:app-core|sdk)(?:/[^"'` + "`" + `\s]*)?))["'` + "`" + `]`)

// mobileConfig are the files every native test or the type-check runs through:
// a change runs the whole lane.
var mobileConfig = []string{
	"frontends/mobile/package.json", "frontends/mobile/pnpm-lock.yaml", "frontends/mobile/pnpm-workspace.yaml",
	"frontends/mobile/app.json", "frontends/mobile/tsconfig*.json",
	"frontends/mobile/jest.config.*", "frontends/mobile/babel.config.*", "frontends/mobile/metro.config.*",
	"frontends/mobile/tests/setup/**",
	// The shared packages' manifests: exports and dependencies the app compiles.
	"packages/app-core/package.json", "packages/app-core/tsconfig*.json", "sdk/ts/package.json",
}

// mobileInert are files under frontends/mobile/ that neither Jest nor tsc reads.
var mobileInert = []string{
	"frontends/mobile/**/*.md", "frontends/mobile/.gitignore", "frontends/mobile/go.mod",
	"frontends/mobile/eslint.config.cjs", "frontends/mobile/prettier.config.js", "frontends/mobile/buf.gen.yaml",
}

func matchAny(patterns []string, p string) bool {
	for _, pat := range patterns {
		if matchGlob(pat, p) {
			return true
		}
	}
	return false
}

// isMobileTestFile is jest.config.cjs's testMatch.
func isMobileTestFile(p string) bool {
	if !strings.HasPrefix(p, mobileDir+"tests/") {
		return false
	}
	for _, suf := range []string{".test.ts", ".test.tsx", ".test.js", ".test.jsx"} {
		if strings.HasSuffix(p, suf) {
			return true
		}
	}
	return false
}

func isScript(p string) bool {
	switch path.Ext(p) {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return true
	}
	return false
}

// MobileGraph is what the native app and its Jest tests import.
type MobileGraph struct {
	// Reach[f] are the Jest files whose runtime import closure contains f.
	Reach map[string][]string
	// Imported holds every file some module of the app imports, types
	// included: the files tsc compiles.
	Imported map[string]bool
	// Unresolved are shared specifiers the graph cannot follow, so a change
	// under the package they name runs the whole lane.
	Unresolved []string
}

// BuildMobileGraph scans frontends/mobile/ and everything it imports. files is
// every tracked or untracked repo path; read returns a file's text.
func BuildMobileGraph(files []string, read func(string) (string, bool)) *MobileGraph {
	exists := map[string]bool{}
	var roots []string
	for _, f := range files {
		exists[f] = true
		// Configuration is not a module of the app (and jest.config's
		// transform patterns read like specifiers); mobileConfig selects it.
		if strings.HasPrefix(f, mobileDir) && isScript(f) && !matchAny(mobileConfig, f) {
			roots = append(roots, f)
		}
	}
	sort.Strings(roots)

	g := &MobileGraph{Reach: map[string][]string{}, Imported: map[string]bool{}}
	exports, valid := appCoreExports(read)
	unresolved := map[string]bool{}
	if !valid {
		unresolved["@reliantlabs/app-core"] = true
	}
	resolve := func(from, spec string) []string {
		if i := strings.IndexAny(spec, "?#"); i > 0 {
			spec = spec[:i]
		}
		var target string
		switch {
		case spec == "@reliantlabs/app-core" || strings.HasPrefix(spec, "@reliantlabs/app-core/"):
			target = exports["."+strings.TrimPrefix(spec, "@reliantlabs/app-core")]
			if target == "" || !exists[target] {
				unresolved["@reliantlabs/app-core"] = true
			}
		case spec == "@reliantlabs/sdk/client":
			target = "sdk/ts/src/client/index.ts"
			if !exists[target] {
				unresolved["@reliantlabs/sdk"] = true
			}
		case strings.HasPrefix(spec, "@reliantlabs/sdk"):
			unresolved["@reliantlabs/sdk"] = true
			return nil
		case strings.HasPrefix(spec, "@/"):
			target = path.Join(mobileDir+"src", strings.TrimPrefix(spec, "@/"))
		case strings.HasPrefix(spec, "#gen/"):
			target = path.Join(mobileDir+"src/gen", strings.TrimPrefix(spec, "#gen/"))
		default:
			target = path.Join(path.Dir(from), spec)
		}
		return resolveWeb(target, exists)
	}

	runtime := map[string][]string{}
	queue := append([]string{}, roots...)
	seen := map[string]bool{}
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		if seen[f] || !isScript(f) {
			continue
		}
		seen[f] = true
		text, ok := read(f)
		if !ok {
			continue
		}
		for _, m := range mobileSpecifier.FindAllStringSubmatch(text, -1) {
			for _, d := range resolve(f, m[1]) {
				g.Imported[d] = true
				queue = append(queue, d)
			}
		}
		for _, m := range mobileSpecifier.FindAllStringSubmatch(typeOnly.ReplaceAllString(text, ""), -1) {
			runtime[f] = append(runtime[f], resolve(f, m[1])...)
		}
	}
	for _, t := range roots {
		if !isMobileTestFile(t) {
			continue
		}
		closure := map[string]bool{t: true}
		next := []string{t}
		for len(next) > 0 {
			f := next[0]
			next = next[1:]
			g.Reach[f] = append(g.Reach[f], t)
			for _, d := range runtime[f] {
				if !closure[d] {
					closure[d] = true
					next = append(next, d)
				}
			}
		}
	}
	for f := range g.Reach {
		sort.Strings(g.Reach[f])
	}
	g.Unresolved = sortedKeys(unresolved)
	return g
}

// attributeToMobile records what a changed file selects in the mobile lane.
// It runs for every change, whatever rules claim it: the app imports files
// that other lanes own.
func (c *classifier) attributeToMobile(ch Change) {
	if matchAny(mobileConfig, ch.Path) {
		c.full[laneMobile] = append(c.full[laneMobile], ch.Path+": the native app's tests or type-check are configured by it")
		return
	}
	g := c.g.Mobile
	own := strings.HasPrefix(ch.Path, mobileDir)
	if own {
		if matchAny(mobileInert, ch.Path) {
			return
		}
		c.mobileTouch = true
	}
	if g == nil {
		return
	}
	for _, spec := range g.Unresolved {
		dir := "packages/app-core/"
		if spec == "@reliantlabs/sdk" {
			dir = "sdk/ts/"
		}
		if strings.HasPrefix(ch.Path, dir) {
			c.full[laneMobile] = append(c.full[laneMobile], ch.Path+": the native app's imports of "+spec+" cannot be resolved safely")
			return
		}
	}
	if g.Imported[ch.Path] {
		c.mobileTouch = true
	}
	if isMobileTestFile(ch.Path) {
		// A deleted test selects nothing: there is nothing left to run.
		if !ch.Deleted {
			c.mobile.add(strings.TrimPrefix(ch.Path, mobileDir), "the test itself changed")
		}
		return
	}
	for _, t := range g.Reach[ch.Path] {
		c.mobile.add(strings.TrimPrefix(t, mobileDir), "imports "+path.Base(ch.Path))
	}
}

// attributeProtoToMobile selects what a .proto regenerates in the native app,
// for a change whose generated TypeScript is not committed yet.
func (c *classifier) attributeProtoToMobile(ch Change) {
	gen := mobileDir + strings.Replace(webGenPath(ch.Path), "src/gen/controlplane/", "src/gen-controlplane/", 1)
	g := c.g.Mobile
	if g == nil || !g.Imported[gen] {
		return
	}
	c.mobileTouch = true
	for _, t := range g.Reach[gen] {
		c.mobile.add(strings.TrimPrefix(t, mobileDir), ch.Path+" regenerates "+path.Base(gen))
	}
}

func (c *classifier) selectMobile() {
	mp := &c.pl.Mobile
	mp.LaneFull = laneFull(c.full[laneMobile])
	mp.Why = map[string]string{}
	for _, f := range sortedKeys(c.mobile.m) {
		mp.Tests = append(mp.Tests, f)
		mp.Why[f] = c.mobile.why(f)
	}
	mp.Selected = mp.Full || c.mobileTouch || len(mp.Tests) > 0
}
