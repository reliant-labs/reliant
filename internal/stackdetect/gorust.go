package stackdetect

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

var goModuleRE = regexp.MustCompile(`(?m)^module\s+(\S+)`)

func detectGo(s *scan) (Unit, bool, string) {
	if !s.file("go.mod") {
		return Unit{}, false, ""
	}
	u := s.unit("go.mod", "a Go module", Stack{ID: "go", Language: "go", Framework: "Go"})
	u.Build = Build{Kind: BuildShell, Command: "go build ./..."}
	u.Runtime = Runtime{Kind: RuntimeService, Note: "forge builds and hosts a service from a Dockerfile: add one"}
	u.External = externalGoRust
	if m := goModuleRE.FindStringSubmatch(s.read("go.mod")); m != nil {
		u.What = "a Go module (" + m[1] + ")"
	}
	if !hasGoMain(s) {
		u.Notes = append(u.Notes, "no `package main` at the module root or in cmd/*: it may be a library, not a program")
		return u, true, ""
	}
	templateBuild(&u, s, "go")
	// The port a Go program binds is in its code, which detection does not
	// read: forge's Dockerfile sets PORT to this guess.
	u.Runtime.Port, u.Runtime.PortSource = 8080, PortGuess
	return u, true, ""
}

// hasGoMain reports a `package main` in a .go file at the directory's root or
// in cmd/<name>/.
func hasGoMain(s *scan) bool {
	dirs := []string{s.abs}
	if entries, err := os.ReadDir(filepath.Join(s.abs, "cmd")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				dirs = append(dirs, filepath.Join(s.abs, "cmd", e.Name()))
			}
		}
	}
	for _, d := range dirs {
		files, _ := filepath.Glob(filepath.Join(d, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(f) //nolint:gosec // the repo's own source
			if err == nil && regexp.MustCompile(`(?m)^package main\b`).Match(raw) {
				return true
			}
		}
	}
	return false
}

var rustWebFrameworks = []struct{ dep, name string }{
	{"axum", "Axum"}, {"actix-web", "Actix Web"}, {"rocket", "Rocket"}, {"warp", "Warp"}, {"poem", "Poem"}, {"tide", "Tide"},
}

func detectRust(s *scan) (Unit, bool, string) {
	if !s.file("Cargo.toml") {
		return Unit{}, false, ""
	}
	var doc struct {
		Package struct {
			Name string `toml:"name"`
		} `toml:"package"`
		Workspace    map[string]any `toml:"workspace"`
		Dependencies map[string]any `toml:"dependencies"`
		Bin          []struct {
			Name string `toml:"name"`
		} `toml:"bin"`
	}
	_, err := toml.Decode(s.read("Cargo.toml"), &doc)
	if err == nil && doc.Workspace != nil && doc.Package.Name == "" {
		return Unit{}, false, s.rel("Cargo.toml") + " declares a [workspace] and no package: a workspace root, not a unit (its crates are found by directory)"
	}
	u := s.unit("Cargo.toml", "a Rust crate", Stack{ID: "rust", Language: "rust", Framework: "Rust"})
	for _, fw := range rustWebFrameworks {
		if _, ok := doc.Dependencies[fw.dep]; ok {
			u.Stack.Framework = "Rust (" + fw.name + ")"
			u.What = "a Rust crate (" + fw.name + ")"
			break
		}
	}
	u.Build = Build{Kind: BuildShell, Command: "cargo build --release", Output: "target/release"}
	u.Runtime = Runtime{Kind: RuntimeService, Note: "forge builds and hosts a service from a Dockerfile: add one"}
	u.External = externalGoRust
	bin := doc.Package.Name
	if len(doc.Bin) > 0 && doc.Bin[0].Name != "" {
		bin = doc.Bin[0].Name
	}
	if bin != "" {
		u.Runtime.Start, u.Runtime.StartSource = "./target/release/"+bin, StartCargoBin
	}
	if bin != "" && (len(doc.Bin) > 0 || s.file("src/main.rs")) {
		templateBuild(&u, s, "rust")
		u.Runtime.Port, u.Runtime.PortSource = 8080, PortGuess
	}
	if err != nil {
		u.Notes = append(u.Notes, "Cargo.toml did not parse: the crate name and framework are unknown")
	}
	return u, true, ""
}
