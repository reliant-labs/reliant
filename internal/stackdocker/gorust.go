package stackdocker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// goData is what the Go template renders.
type goData struct {
	Label       string
	GoVersion   string
	Package     string
	CopyAll     bool
	Runtime     string
	RuntimeDirs []string
	Port        int
}

var (
	goDirectiveRE = regexp.MustCompile(`(?m)^go\s+(\d+)\.(\d+)`)
	goMainRE      = regexp.MustCompile(`(?m)^package main\b`)
	goModuleRE    = regexp.MustCompile(`(?m)^module\s+(\S+)`)
	goReplaceRE   = regexp.MustCompile(`(?m)^\s*(?:replace\s+)?\S+(?:\s+\S+)?\s*=>\s*\.{1,2}/`)
)

func buildGo(in *input) (any, error) {
	if !in.exists("go.mod") {
		return nil, errors.New("no go.mod in the build context")
	}
	gomod := in.read("go.mod")
	d := &goData{Label: in.unit.Stack.Framework, GoVersion: goLatestMinor, Runtime: goRuntime, Port: in.resolvePort()}
	if m := goDirectiveRE.FindStringSubmatch(gomod); m != nil {
		major, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		switch {
		case major == 1 && minor < goMinor(goOldestMinor):
			// The go line is a minimum, and an older line gets no fixes: its
			// standard library fails the vulnerability gate. The oldest supported
			// line, not the newest: it is the smaller step, and 1.27 dropped
			// GODEBUG settings that keep an older module's behavior.
			d.GoVersion = goOldestMinor
			in.assume("go.mod asks for Go %s.%s, which the Go project no longer supports: the image is built with Go %s, the oldest line that still gets fixes. go.mod still sets the language version and the GODEBUG defaults; to build with another Go, write a Dockerfile (forge project detect --write-dockerfile)", m[1], m[2], goOldestMinor)
		case major == 1 && minor <= goMinor(goLatestMinor):
			d.GoVersion = fmt.Sprintf("%d.%d", major, minor)
		default:
			in.assume("go.mod asks for Go %s.%s, newer than the golang image line forge pins (%s): the image is golang:%s-alpine with GOTOOLCHAIN=auto, which downloads the toolchain go.mod needs", m[1], m[2], goLatestMinor, goLatestMinor)
		}
	}
	if goReplaceRE.MatchString(gomod) || in.exists("vendor") {
		d.CopyAll = true
	}
	mains, err := goMains(in)
	if err != nil {
		return nil, err
	}
	switch {
	case len(mains) == 0:
		return nil, errors.New("no `package main` at the module root or in cmd/*/")
	case len(mains) == 1:
		d.Package = mains[0]
	default:
		d.Package = pickMain(in, gomod, mains)
		in.assume("several main packages (%s): the image builds %s, picked by the module's name; to run another, write a Dockerfile (forge project detect --write-dockerfile)", strings.Join(mains, ", "), d.Package)
	}
	in.assume("the program is assumed to listen on $PORT (the image sets PORT=%d); a Go program that binds a fixed port must read PORT", d.Port)
	for _, dir := range []string{"templates", "static", "public", "migrations"} {
		if st, err := os.Stat(filepath.Join(in.dir, dir)); err == nil && st.IsDir() {
			d.RuntimeDirs = append(d.RuntimeDirs, dir)
		}
	}
	if len(d.RuntimeDirs) > 0 {
		in.assume("%s are copied beside the binary (the image's working directory) in case the program reads them at run time", strings.Join(d.RuntimeDirs, ", "))
	}
	return d, nil
}

// goMinor is the minor number of a "1.<minor>" Go line.
func goMinor(line string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(line, "1."))
	return n
}

// goMains lists the build targets of the module's main packages: "." for the
// module root, "./cmd/<x>" for each cmd/<x>.
func goMains(in *input) ([]string, error) {
	var out []string
	isMain := func(rel string) bool {
		files, _ := filepath.Glob(filepath.Join(in.dir, rel, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			if raw, err := os.ReadFile(f); err == nil && goMainRE.Match(raw) { //nolint:gosec // the repo's own source
				return true
			}
		}
		return false
	}
	if isMain(".") {
		out = append(out, ".")
	}
	entries, _ := os.ReadDir(filepath.Join(in.dir, "cmd"))
	for _, e := range entries {
		if e.IsDir() && isMain(filepath.Join("cmd", e.Name())) {
			out = append(out, "./cmd/"+e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// pickMain chooses among several mains: the root one, else the cmd directory
// named after the module (or the unit's directory), else the first by name.
func pickMain(in *input, gomod string, mains []string) string {
	for _, m := range mains {
		if m == "." {
			return m
		}
	}
	names := []string{filepath.Base(in.unit.Dir)}
	if m := goModuleRE.FindStringSubmatch(gomod); m != nil {
		names = append([]string{filepath.Base(m[1])}, names...)
	}
	for _, n := range names {
		for _, m := range mains {
			if filepath.Base(m) == n {
				return m
			}
		}
	}
	return mains[0]
}

// rustData is what the Rust template renders.
type rustData struct {
	Label           string
	RustVersion     string
	Bin             string
	Runtime         string
	BuildPackages   []string
	RuntimePackages []string
	DependencyLayer bool
	HasLib          bool
	Locked          bool
	Port            int
}

func buildRust(in *input) (any, error) {
	if !in.exists("Cargo.toml") {
		return nil, errors.New("no Cargo.toml in the build context")
	}
	var doc struct {
		Package struct {
			Name        string `toml:"name"`
			RustVersion string `toml:"rust-version"`
		} `toml:"package"`
		Lib       map[string]any `toml:"lib"`
		Workspace map[string]any `toml:"workspace"`
		Bin       []struct {
			Name string `toml:"name"`
		} `toml:"bin"`
		Dependencies map[string]any `toml:"dependencies"`
	}
	if _, err := toml.Decode(in.read("Cargo.toml"), &doc); err != nil {
		return nil, fmt.Errorf("parse Cargo.toml: %w", err)
	}
	if doc.Package.Name == "" {
		return nil, errors.New("the Cargo.toml has no [package] name")
	}
	d := &rustData{Label: in.unit.Stack.Framework, RustVersion: rustDefault, Runtime: rustRuntime, Port: in.resolvePort()}
	d.Bin = doc.Package.Name
	if len(doc.Bin) > 0 && doc.Bin[0].Name != "" {
		d.Bin = doc.Bin[0].Name
		if len(doc.Bin) > 1 {
			in.assume("several [[bin]] targets: the image runs %s, the first", d.Bin)
		}
	}
	if doc.Package.RustVersion != "" {
		parts := strings.Split(doc.Package.RustVersion, ".")
		if len(parts) >= 2 {
			want, _ := strconv.Atoi(parts[1])
			have, _ := strconv.Atoi(strings.Split(rustDefault, ".")[1])
			if parts[0] == "1" && want > have {
				in.assume("Cargo.toml's rust-version %s is newer than the rust image line forge pins (%s): the build may fail", doc.Package.RustVersion, rustDefault)
			}
		}
	}
	d.Locked = in.exists("Cargo.lock")
	if !d.Locked {
		in.assume("no Cargo.lock: the image resolves crate versions at build time (commit a lockfile for reproducible builds)")
	}
	d.HasLib = doc.Lib != nil || in.exists("src/lib.rs")
	// The dependency layer needs a plain single-package crate whose main is
	// src/main.rs; anything with a workspace, a build script or path
	// dependencies builds on the whole context instead.
	d.DependencyLayer = doc.Workspace == nil && in.exists("src/main.rs") && !in.exists("build.rs") && len(doc.Bin) == 0 && !hasPathDep(doc.Dependencies)
	if in.exists("benches") || in.exists("examples") {
		d.DependencyLayer = false
	}
	if !in.exists("src/main.rs") && len(doc.Bin) == 0 && !in.exists("src/bin") {
		return nil, errors.New("no src/main.rs and no [[bin]] target: the crate builds no program")
	}
	for dep := range doc.Dependencies {
		switch dep {
		case "openssl", "native-tls", "openssl-sys":
			d.BuildPackages = append(d.BuildPackages, "pkg-config", "libssl-dev")
			d.RuntimePackages = append(d.RuntimePackages, "libssl3")
		}
	}
	in.assume("the program is assumed to listen on $PORT (the image sets PORT=%d); a Rust program that binds a fixed port must read PORT", d.Port)
	return d, nil
}

func hasPathDep(deps map[string]any) bool {
	for _, v := range deps {
		if m, ok := v.(map[string]any); ok {
			if _, ok := m["path"]; ok {
				return true
			}
		}
	}
	return false
}
