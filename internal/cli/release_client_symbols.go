package cli

// A mobile app's debug files, declared as build outputs (kcl/schema.k
// BuildOutput.kind, client_app) and filed by the release cut.
//
// `forge obs client-symbols upload` files a build's dSYMs, R8 mapping, NDK
// libraries or source maps when CI runs it. An app whose build forge cuts
// releases of declares them instead, beside the file it ships:
//
//	forge.BuildOutput {path = "app/build/outputs/bundle/release/app-release.aab", client_app = "shop-android", version_cmd = [...]}
//	forge.BuildOutput {path = "app/build/outputs/mapping/release/mapping.txt", kind = "mapping", client_app = "shop-android"}
//
// and `forge env build <env> --release` files them through the same function
// the upload command uses (fileClientSymbols): the same assembly, the same
// store, the same keying by (app, build).
//
// THE BUILD. A build's debug files are keyed by what the app reports as
// app.build, which nothing in the files says. It is the debug output's own
// version_cmd (run once, at the cut), else the version of the app's SHIPPED
// output in the same build (the output that names the same client_app and no
// kind, with a version_cmd): the build number the release records for the
// .aab / .ipa is the build its debug files belong to. Neither: the cut is
// refused, naming both ways to declare it.
//
// NOT RELEASE ARTIFACTS. A debug file is not something an env deploys:
// harvestDeclaredOutputs leaves it out of the ledger, so it is never
// promoted, compared, SBOM'd or shipped. The filing is keyed by the build the
// release's shipped output carries, which is what ties the two together.
//
// A DEBUG OUTPUT THAT CANNOT BE FILED REFUSES THE CUT, like a declared output
// that matched no file: it matched nothing, it is not the kind it declares
// (a `mapping` output that is a source map), it has no build, or the store
// refused it (no registry credential for a hosted env). The plan is made
// right after the outputs are harvested, so a missing build number refuses
// before any work; the filing runs last before the ledger write, so a cut
// refused by a later check files nothing. A plain build files nothing.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/clientsymbols"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/symbolicate"
)

// cutDeclaredOutputs harvests the declared outputs a cut records
// (harvestDeclaredOutputs, refusing one that matched no file) and plans the
// debug outputs it files.
func cutDeclaredOutputs(ctx context.Context, projectDir, env, version string, entities *KCLEntities) (map[string]release.Artifact, []*releaseClientSymbols, error) {
	stamp := &declaredOutputStamp{Env: env, Release: version}
	declared, missing, err := harvestDeclaredOutputs(ctx, projectDir, entities, stamp)
	if err != nil {
		return nil, nil, fmt.Errorf("--release %s: %w", version, err)
	}
	if len(missing) > 0 {
		return nil, nil, errMissingDeclaredOutputs(version, missing)
	}
	plan, err := planReleaseClientSymbols(ctx, projectDir, entities, declared, stamp)
	if err != nil {
		return nil, nil, fmt.Errorf("--release %s: %w", version, err)
	}
	return declared, plan, nil
}

// releaseClientSymbols is one (app, build)'s debug outputs a cut files.
type releaseClientSymbols struct {
	App, Build string
	// Inputs are the files (and .dSYM bundles) to assemble, absolute.
	Inputs []string
	// Kinds are the debug file kinds the outputs declare.
	Kinds map[string]bool
	// Outputs name the declarations, "<workload>: <path>", for messages.
	Outputs []string
}

// planReleaseClientSymbols groups the env's debug outputs by (app, build).
// shipped is what harvestDeclaredOutputs recorded (its versions are the
// shipped outputs' builds); stamp runs a debug output's own version_cmd.
func planReleaseClientSymbols(ctx context.Context, projectDir string, entities *KCLEntities, shipped map[string]release.Artifact, stamp *declaredOutputStamp) ([]*releaseClientSymbols, error) {
	files, _, err := matchDeclaredOutputs(ctx, projectDir, entities)
	if err != nil {
		return nil, err
	}
	// The files of each debug output, in declaration order.
	type debugOutput struct {
		workload string
		output   BuildOutput
		files    []declaredOutputFile
	}
	var outputs []*debugOutput
	byOutput := map[string]*debugOutput{}
	for _, f := range files {
		if !f.Output.IsDebugFile() {
			continue
		}
		k := f.Workload + "\x00" + f.Output.Path
		d, ok := byOutput[k]
		if !ok {
			d = &debugOutput{workload: f.Workload, output: f.Output}
			byOutput[k] = d
			outputs = append(outputs, d)
		}
		d.files = append(d.files, f)
	}
	groups := map[[2]string]*releaseClientSymbols{}
	var plan []*releaseClientSymbols
	for _, d := range outputs {
		where := d.workload + ": " + d.output.Path
		// KCL refuses these; an env document is decoded without it.
		if !slices.Contains(symbolicate.Kinds, d.output.Kind) || !clientsymbols.ValidApp(d.output.ClientApp) {
			return nil, fmt.Errorf("debug output %s: kind %q of client app %q: the kind is one of %s, and the app a forge.ClientApp name",
				where, d.output.Kind, d.output.ClientApp, strings.Join(symbolicate.Kinds, ", "))
		}
		build, err := debugOutputBuild(ctx, d.files, files, shipped, stamp)
		if err != nil {
			return nil, fmt.Errorf("debug output %s (%s of client app %s): %w", where, d.output.Kind, d.output.ClientApp, err)
		}
		inputs := debugOutputInputs(d.output.Kind, d.files)
		if len(inputs) == 0 {
			return nil, fmt.Errorf("debug output %s matched no %s file", where, d.output.Kind)
		}
		k := [2]string{d.output.ClientApp, build}
		g, ok := groups[k]
		if !ok {
			g = &releaseClientSymbols{App: d.output.ClientApp, Build: build, Kinds: map[string]bool{}}
			groups[k] = g
			plan = append(plan, g)
		}
		g.Inputs = append(g.Inputs, inputs...)
		g.Kinds[d.output.Kind] = true
		g.Outputs = append(g.Outputs, where)
	}
	return plan, nil
}

// debugOutputBuild is the build a debug output's files belong to: its own
// version_cmd's, else the one version of the app's shipped outputs in the
// same workload.
func debugOutputBuild(ctx context.Context, own, all []declaredOutputFile, shipped map[string]release.Artifact, stamp *declaredOutputStamp) (string, error) {
	first := own[0]
	if len(first.Output.VersionCmd) > 0 {
		env := []string{
			"FORGE_RELEASE=" + stamp.Release,
			"FORGE_ENV=" + stamp.Env,
			"FORGE_WORKLOAD=" + first.Workload,
			"FORGE_OUTPUT_PATH=" + first.Rel,
			"FORGE_OUTPUT_FILE=" + first.abs(),
		}
		return runDeclaredOutputCmd(ctx, first, "version_cmd", first.Output.VersionCmd, env)
	}
	builds := map[string]bool{}
	for _, f := range all {
		if f.Workload != first.Workload || f.Output.IsDebugFile() || f.Output.ClientApp != first.Output.ClientApp || len(f.Output.VersionCmd) == 0 {
			continue
		}
		if art, ok := shipped[f.key()]; ok && art.Version != "" {
			builds[art.Version] = true
		}
	}
	switch len(builds) {
	case 1:
		for b := range builds {
			return b, nil
		}
	case 0:
		return "", fmt.Errorf("no build to file it under: give it a version_cmd that prints the build the app reports as app.build, "+
			"or declare the app's shipped output in the same build with client_app = %q and a version_cmd", first.Output.ClientApp)
	}
	list := make([]string, 0, len(builds))
	for b := range builds {
		list = append(list, b)
	}
	sort.Strings(list)
	return "", fmt.Errorf("the shipped outputs of client app %s print %d builds (%s): give the debug output its own version_cmd", first.Output.ClientApp, len(list), strings.Join(list, ", "))
}

// debugOutputInputs are the files of a debug output to assemble: a file
// inside a .dSYM bundle stands for its bundle (Assemble reads the bundle's
// DWARF; its Info.plist is no debug file). Preserve declared ELF directories
// so Assemble can skip stripped dependencies beside the app's debug libraries.
func debugOutputInputs(kind string, files []declaredOutputFile) []string {
	if kind == symbolicate.KindELF && len(files) > 0 {
		p := filepath.Join(files[0].Dir, filepath.FromSlash(files[0].Output.Path))
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return []string{p}
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		rel := f.Rel
		switch kind {
		case symbolicate.KindDSYM:
			if i := strings.Index(rel, ".dSYM/"); i >= 0 {
				rel = rel[:i+len(".dSYM")]
			}
		case symbolicate.KindELF:
			if base := filepath.Base(rel); !strings.HasSuffix(base, ".so") && !strings.HasSuffix(base, ".so.dbg") {
				continue
			}
		}
		p := filepath.Join(f.Dir, filepath.FromSlash(rel))
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// check refuses a build whose files are not the kinds its outputs declare.
func (g *releaseClientSymbols) check(m symbolicate.Manifest) error {
	got := map[string]bool{}
	for _, f := range m.Files {
		if !g.Kinds[f.Kind] {
			return fmt.Errorf("%w: %s is a %s file, and the debug outputs of client app %s build %s (%s) declare %s",
				symbolicate.ErrNotDebugFile, f.Path, f.Kind, g.App, g.Build, strings.Join(g.Outputs, "; "), strings.Join(sortedKeys(g.Kinds), ", "))
		}
		got[f.Kind] = true
	}
	for k := range g.Kinds {
		if !got[k] {
			return fmt.Errorf("%w: the debug outputs of client app %s build %s (%s) declare %s files and hold none",
				symbolicate.ErrNotDebugFile, g.App, g.Build, strings.Join(g.Outputs, "; "), k)
		}
	}
	return nil
}

// fileReleaseClientSymbols files every planned build, reporting each on w.
func fileReleaseClientSymbols(ctx context.Context, w io.Writer, projectDir, env string, entities *KCLEntities, plan []*releaseClientSymbols) error {
	for _, g := range plan {
		warn := func(s string) { fmt.Fprintf(w, "[build]   Warning: client app %s build %s: %s\n", g.App, g.Build, s) }
		opts := clientSymbolsAssembleOptions(true, warn)
		opts.Check = g.check
		store, filed, err := fileClientSymbols(ctx, projectDir, env, entities, clientSymbolsFiling{App: g.App, Build: g.Build, Inputs: g.Inputs, Opts: opts})
		if err != nil {
			return fmt.Errorf("filing the debug files of client app %s build %s (%s): %w", g.App, g.Build, strings.Join(g.Outputs, "; "), err)
		}
		where := filed.Dir
		if filed.Repository != "" {
			where = filed.Repository + ":" + filed.Tag + "@" + filed.Digest
		}
		fmt.Fprintf(w, "[build]   Filed %d debug file(s) of client app %s build %s (%s store): %s\n", len(filed.Files), g.App, g.Build, store, where)
	}
	return nil
}
