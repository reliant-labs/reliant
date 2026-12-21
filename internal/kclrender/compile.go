package kclrender

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	kcl "kcl-lang.io/kcl-go"

	"github.com/reliant-labs/forge/internal/kclmod"
)

// compileOptions assembles the evaluation of source — a package directory or
// a .k file, absolute — rendered in workDir, from the caller's own options
// (cli) and what the owning kcl.mod declares.
//
// It reproduces, option for option, what kpm's client.Run did for a local
// source until forge stopped linking kpm (see internal/kclmod), so a project's
// output is byte-identical across that change:
//
//   - The package home is the directory of the kcl.mod that owns source
//     (kclmod.FindRoot). With no kcl.mod anywhere above it, kpm made a
//     virtual package of source's own directory.
//   - Compile options merge in the order kcl.mod [profile], then a kcl.yaml
//     in the package home, then the caller's — later wins, lists append.
//   - The files to compile: source itself when it is not the package home;
//     otherwise the caller's, else kcl.yaml's, else the profile's entries,
//     else the package home.
//   - Every [dependencies] entry, resolved to a local directory, is appended
//     to the external packages after the caller's.
func compileOptions(ctx context.Context, workDir, source string, cli *kcl.Option, stderr io.Writer) (*kcl.Option, error) {
	home := kclmod.FindRoot(source)
	modOpts := kcl.NewOption()
	if home != "" {
		mod, err := kclmod.Load(home)
		if err != nil {
			return nil, err
		}
		modOpts = profileOptions(mod)
	} else {
		home = source
		if info, err := os.Stat(source); err == nil && !info.IsDir() {
			home = filepath.Dir(source)
		}
	}

	if !strings.EqualFold(source, home) {
		cli.KFilenameList = []string{source}
	}
	yamlOpts := settingsOptions(home)

	opts := kcl.NewOption()
	opts.Merge(*modOpts, *yamlOpts, *cli)
	opts.KFilenameList = nil
	for _, files := range [][]string{modOpts.KFilenameList, yamlOpts.KFilenameList, cli.KFilenameList} {
		if len(files) != 0 {
			opts.KFilenameList = files
		}
	}
	if len(opts.KFilenameList) == 0 {
		opts.KFilenameList = []string{home}
	}
	// A `${pkg-name:KCL_MOD}` entry names the package by its import alias.
	for i, f := range opts.KFilenameList {
		if !isModRelative(f) {
			continue
		}
		m := modRelativeRE.FindStringSubmatch(f)
		if m == nil {
			return nil, fmt.Errorf("invalid mod relative path: %s", f)
		}
		if name := strings.TrimSuffix(m[1], ":"); name != "" {
			opts.KFilenameList[i] = "${" + strings.ReplaceAll(name, "-", "_") + ":KCL_MOD}" + m[2]
		}
	}

	deps, err := kclmod.ResolveDeps(ctx, home, stderr)
	if err != nil {
		return nil, err
	}
	for _, d := range deps {
		opts.Merge(kcl.WithExternalPkgs(d.ExternalPkgArg()))
	}
	return opts, opts.Err
}

// modRelativeRE parses a KCL mod-relative path, `${KCL_MOD}…` or
// `${<pkg>:KCL_MOD}…`, capturing `<pkg>:` and the rest.
var modRelativeRE = regexp.MustCompile(`^\$\{([a-zA-Z0-9_-]+:)?KCL_MOD\}(.*)$`)

// isModRelative reports whether a path is mod-relative anywhere in it, the
// test kpm applied before anchoring a relative path to a directory.
var isModRelative = regexp.MustCompile(`\$\{([a-zA-Z0-9_-]+:)?KCL_MOD\}/`).MatchString

// anchor makes each relative, non-mod-relative file in files relative to dir.
func anchor(dir string, files []string) []string {
	var out []string
	for _, f := range files {
		if !filepath.IsAbs(f) && !isModRelative(f) {
			f = filepath.Join(dir, f)
		}
		out = append(out, f)
	}
	return out
}

// profileOptions is a kcl.mod's [profile] as compile options.
func profileOptions(mod *kclmod.Mod) *kcl.Option {
	opts := kcl.NewOption()
	p := mod.Profile
	if p == nil {
		return opts
	}
	if p.Entries != nil {
		for _, entry := range *p.Entries {
			if filepath.Ext(entry) == ".yaml" {
				opts.Merge(kcl.WithSettings(entry))
			} else {
				opts.Merge(kcl.WithKFilenames(entry))
			}
		}
	}
	if p.DisableNone != nil {
		opts.Merge(kcl.WithDisableNone(*p.DisableNone))
	}
	if p.SortKeys != nil {
		opts.Merge(kcl.WithSortKeys(*p.SortKeys))
	}
	if p.Selectors != nil {
		opts.Merge(kcl.WithSelectors(*p.Selectors...))
	}
	if p.Overrides != nil {
		opts.Merge(kcl.WithOverrides(*p.Overrides...))
	}
	if p.Options != nil {
		opts.Merge(kcl.WithOptions(*p.Options...))
	}
	opts.KFilenameList = anchor(mod.Dir, opts.KFilenameList)
	return opts
}

// settingsOptions is the kcl.yaml in dir as compile options, or none.
func settingsOptions(dir string) *kcl.Option {
	opts := kcl.NewOption()
	path := filepath.Join(dir, "kcl.yaml")
	if _, err := os.Stat(path); err == nil {
		opts.Merge(kcl.WithSettings(path))
	}
	opts.KFilenameList = anchor(dir, opts.KFilenameList)
	return opts
}
