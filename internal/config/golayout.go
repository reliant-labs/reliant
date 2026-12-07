package config

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// golayout.go — where forge emits a project's OWN generated Go support
// packages: the typed config loader (config_gen.go, roots_gen.go) and the
// middleware package (middleware.go, procedures_gen.go, the MCP tool table).
//
// They are implementation plumbing, so a project scaffolded today gets them
// under internal/ — internal/config and internal/middleware — where Go keeps
// them out of the project's public, semver-bound API. Projects scaffolded
// before v1.19.0 have them at pkg/config and pkg/middleware, and keep them
// there with no change: the layout is DERIVED from the tree, so a project
// whose pkg/config already holds forge's config package stays on pkg/ until
// `forge fix internal-packages` moves it. A project that wants either
// package public re-exports it from a package of its own under pkg/
// (`type Config = config.Config`), which this resolution recognises and does
// not mistake for the legacy layout.
//
// Resolution, per package:
//
//  1. forge.yaml's `layout.config_package` / `layout.middleware_package`
//     pin, when set;
//  2. pkg/<name>, when it holds the project's legacy package: Go files, none
//     of which imports internal/<name> (a re-export does);
//  3. internal/<name> otherwise.
//
// A legacy pkg/<name> beside forge's generated files under internal/<name>
// is a half-finished move, and [ResolveGoLayout] reports it rather than
// guessing which half the project's code imports.
//
// Forge's own libraries, github.com/reliant-labs/forge/pkg/config and
// .../pkg/middleware, are a different thing and do not move.

// The values `layout.config_package` and `layout.middleware_package` accept.
// Each is the package's directory relative to the project root, which is
// also its import path relative to the module path.
const (
	// ConfigPackageInternal is where a project scaffolded since v1.19.0
	// gets its generated config package.
	ConfigPackageInternal = "internal/config"
	// ConfigPackageLegacy is where earlier projects have it.
	ConfigPackageLegacy = "pkg/config"
	// MiddlewarePackageInternal is where a project scaffolded since
	// v1.19.0 gets its middleware package.
	MiddlewarePackageInternal = "internal/middleware"
	// MiddlewarePackageLegacy is where earlier projects have it.
	MiddlewarePackageLegacy = "pkg/middleware"
)

// InternalPackagesCodemod is the `forge fix` codemod that moves a project's
// generated config and middleware packages from pkg/ to internal/.
const InternalPackagesCodemod = "internal-packages"

// LayoutConfig is the optional `layout:` block of forge.yaml. Absent, both
// packages resolve from the tree (see golayout.go); a value pins one.
//
//	layout:
//	  config_package: pkg/config          # or internal/config
//	  middleware_package: pkg/middleware  # or internal/middleware
//
// The pin is the escape hatch, not the switch: a new project needs none,
// and an existing one moves with `forge fix internal-packages`, which also
// drops a pin that would hold it back.
type LayoutConfig struct {
	// ConfigPackage is the project-relative directory of the generated
	// config package: "internal/config" or "pkg/config".
	ConfigPackage string `yaml:"config_package,omitempty"`
	// MiddlewarePackage is the project-relative directory of the
	// middleware package: "internal/middleware" or "pkg/middleware".
	MiddlewarePackage string `yaml:"middleware_package,omitempty"`
}

// GoLayout is a project's resolved layout: the project-relative,
// slash-separated directory of each generated support package.
type GoLayout struct {
	// ConfigDir is the config package's directory ("internal/config").
	ConfigDir string
	// MiddlewareDir is the middleware package's directory
	// ("internal/middleware").
	MiddlewareDir string
}

// DefaultGoLayout is the layout of a project scaffolded since v1.19.0.
func DefaultGoLayout() GoLayout {
	return GoLayout{ConfigDir: ConfigPackageInternal, MiddlewareDir: MiddlewarePackageInternal}
}

// LegacyGoLayout is the layout of a project scaffolded before v1.19.0.
func LegacyGoLayout() GoLayout {
	return GoLayout{ConfigDir: ConfigPackageLegacy, MiddlewareDir: MiddlewarePackageLegacy}
}

// ConfigImport is the config package's import path under module.
func (l GoLayout) ConfigImport(module string) string { return module + "/" + l.ConfigDir }

// MiddlewareImport is the middleware package's import path under module.
func (l GoLayout) MiddlewareImport(module string) string { return module + "/" + l.MiddlewareDir }

// ConfigFile is a file of the config package, relative to the project root
// in the OS's separator form ("internal/config/config_gen.go").
func (l GoLayout) ConfigFile(name string) string {
	return filepath.Join(filepath.FromSlash(l.ConfigDir), name)
}

// MiddlewareFile is a file of the middleware package, relative to the
// project root in the OS's separator form.
func (l GoLayout) MiddlewareFile(name string) string {
	return filepath.Join(filepath.FromSlash(l.MiddlewareDir), name)
}

// ConfigPath is the config package's directory under projectDir, joined
// with elem.
func (l GoLayout) ConfigPath(projectDir string, elem ...string) string {
	return filepath.Join(append([]string{projectDir, filepath.FromSlash(l.ConfigDir)}, elem...)...)
}

// MiddlewarePath is the middleware package's directory under projectDir,
// joined with elem.
func (l GoLayout) MiddlewarePath(projectDir string, elem ...string) string {
	return filepath.Join(append([]string{projectDir, filepath.FromSlash(l.MiddlewareDir)}, elem...)...)
}

// IsConfigImport reports whether importPath is the project's generated config
// package under module, in this layout.
func (l GoLayout) IsConfigImport(module, importPath string) bool {
	return importPath == l.ConfigImport(module)
}

// IsMiddlewareImport reports whether importPath is the project's middleware
// package under module, in this layout.
func (l GoLayout) IsMiddlewareImport(module, importPath string) bool {
	return importPath == l.MiddlewareImport(module)
}

// GoLayoutFor resolves the layout of the project at projectDir and never
// fails: a half-finished move resolves to the legacy pkg/ directory, which
// is what the project's code imported before the move began. The generate
// pipeline reports that state through [ResolveGoLayout]; every other reader
// takes this one.
func GoLayoutFor(projectDir string) GoLayout {
	l, _ := ResolveGoLayout(projectDir)
	return l
}

// GoLayout resolves this config's project layout: the `layout:` pin it
// loaded, else the tree under the directory it was loaded from. A
// hand-constructed config (no directory) resolves pins only, defaulting to
// [DefaultGoLayout].
func (c *ProjectConfig) GoLayout() GoLayout {
	if c == nil {
		return DefaultGoLayout()
	}
	l, _ := resolveGoLayout(c.projectDir, c.Layout)
	return l
}

// ResolveGoLayout resolves the layout of the project at projectDir from its
// forge.yaml pin and its tree (see golayout.go). The error names a state
// forge will not guess about — a legacy package beside forge's generated
// files at the new path — with the edits that clear it; the layout returned
// beside it is [GoLayoutFor]'s.
func ResolveGoLayout(projectDir string) (GoLayout, error) {
	var pin LayoutConfig
	if pc, err := LoadProjectDir(projectDir); err == nil {
		pin = pc.Layout
	} else if !os.IsNotExist(err) {
		// A forge.yaml that does not load has already failed the command
		// that loaded it first; read just the pin so a typo elsewhere in
		// the file does not move the packages.
		pin = readLayoutPin(projectDir)
	}
	return resolveGoLayout(projectDir, pin)
}

// readLayoutPin reads only forge.yaml's `layout:` block, for a forge.yaml
// LoadProject rejects.
func readLayoutPin(projectDir string) LayoutConfig {
	data, err := os.ReadFile(filepath.Join(projectDir, ProjectConfigFile)) //nolint:gosec // project dir + fixed name
	if err != nil {
		return LayoutConfig{}
	}
	var doc struct {
		Layout LayoutConfig `yaml:"layout"`
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return LayoutConfig{}
	}
	return doc.Layout
}

func resolveGoLayout(projectDir string, pin LayoutConfig) (GoLayout, error) {
	cfgDir, cfgErr := resolvePackageDir(projectDir, pin.ConfigPackage, "config", "layout.config_package",
		ConfigPackageLegacy, ConfigPackageInternal, configGeneratedFiles)
	mwDir, mwErr := resolvePackageDir(projectDir, pin.MiddlewarePackage, "middleware", "layout.middleware_package",
		MiddlewarePackageLegacy, MiddlewarePackageInternal, isMiddlewareGenerated)
	l := GoLayout{ConfigDir: cfgDir, MiddlewareDir: mwDir}
	if cfgErr != nil {
		return l, cfgErr
	}
	return l, mwErr
}

// configGeneratedFiles reports whether name is a file forge's config codegen
// writes into the config package.
func configGeneratedFiles(name string) bool {
	return name == "config_gen.go" || name == "roots_gen.go"
}

// isMiddlewareGenerated reports whether name is a file forge's codegen writes
// into the middleware package (procedures_gen.go, mcp_tools_<svc>_gen.go).
func isMiddlewareGenerated(name string) bool {
	return strings.HasSuffix(name, "_gen.go")
}

// resolvePackageDir resolves one package's directory: the pin, else the
// legacy directory when it holds the project's package, else the internal
// one.
func resolvePackageDir(projectDir, pinned, name, key, legacy, internal string, generated func(string) bool) (string, error) {
	if p := normalizeLayoutValue(pinned); p == legacy || p == internal {
		return p, nil
	}
	if projectDir == "" || !holdsLegacyPackage(projectDir, legacy, internal) {
		return internal, nil
	}
	if gen := generatedIn(projectDir, internal, generated); gen != "" {
		return legacy, fmt.Errorf("%s holds the project's %s package and %s holds forge's generated %s: a move from %s to %s is half done. "+
			"Finish it with `forge fix %s` (it moves %s to %s and rewrites the imports), "+
			"or delete %s to stay on %s, or pin `%s: %s` in forge.yaml",
			legacy, name, internal, path.Join(internal, gen), legacy, internal,
			InternalPackagesCodemod, legacy, internal, path.Join(internal, gen), legacy, key, legacy)
	}
	return legacy, nil
}

// holdsLegacyPackage reports whether projectDir's legacy directory holds the
// project's own copy of the package — Go files, none of which imports the
// internal one. A pkg/ package that imports internal/<name> is the
// re-export a project writes to publish it, not the legacy layout.
func holdsLegacyPackage(projectDir, legacy, internal string) bool {
	entries, err := os.ReadDir(filepath.Join(projectDir, filepath.FromSlash(legacy)))
	if err != nil {
		return false
	}
	var goFiles []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		if strings.HasSuffix(e.Name(), "_gen.go") {
			// Generated output is the legacy package by definition, and
			// can be large: decide without reading it.
			return true
		}
		goFiles = append(goFiles, e.Name())
	}
	reexport := []byte("/" + internal + `"`)
	for _, name := range goFiles {
		src, err := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(legacy), name)) //nolint:gosec // project dir + listed entry
		if err == nil && bytes.Contains(importBlock(src), reexport) {
			return false
		}
	}
	return len(goFiles) > 0
}

// importBlock is src up to its first top-level declaration after the imports:
// enough to see an import without scanning a whole file.
func importBlock(src []byte) []byte {
	for _, marker := range []string{"\nfunc ", "\ntype ", "\nvar ", "\nconst "} {
		if i := bytes.Index(src, []byte(marker)); i >= 0 {
			src = src[:i]
		}
	}
	return src
}

// generatedIn names the first file under projectDir's dir that generated
// accepts, "" when there is none.
func generatedIn(projectDir, dir string, generated func(string) bool) string {
	entries, err := os.ReadDir(filepath.Join(projectDir, filepath.FromSlash(dir)))
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() && generated(e.Name()) {
			return e.Name()
		}
	}
	return ""
}

// normalizeLayoutValue cleans a `layout:` value: slashes, no leading "./",
// no trailing "/".
func normalizeLayoutValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	return strings.TrimPrefix(path.Clean(filepath.ToSlash(v)), "./")
}

// validateLayout rejects a `layout:` value other than the two each key
// accepts, so a typo is a load error rather than a pin that resolves from
// the tree.
func validateLayout(cfg *ProjectConfig, root *yaml.Node) []validationIssue {
	var out []validationIssue
	check := func(key, raw, legacy, internal string) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		if v := normalizeLayoutValue(raw); v == legacy || v == internal {
			return
		}
		line, col := findNodePos(root, []string{"layout", key})
		out = append(out, validationIssue{line: line, column: col,
			msg: fmt.Sprintf("layout.%s value %q is invalid", key, raw),
			fix: fmt.Sprintf("use %s (the default for a new project) or %s (the layout of a project scaffolded before v1.19.0), or drop the key to derive it from the tree.", internal, legacy)})
	}
	check("config_package", cfg.Layout.ConfigPackage, ConfigPackageLegacy, ConfigPackageInternal)
	check("middleware_package", cfg.Layout.MiddlewarePackage, MiddlewarePackageLegacy, MiddlewarePackageInternal)
	return out
}
