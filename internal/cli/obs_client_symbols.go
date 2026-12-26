package cli

// `forge obs client-symbols upload <env> <app> --build <build> <files...>` —
// file a mobile app build's debug files, so its crashes and errors group on
// (and read as) source frames: dSYMs (iOS), the R8 / ProGuard mapping.txt
// and unstripped NDK libraries (Android), the bundle's source map (React
// Native). pkg/symbolicate says what
// each resolves and how symbolicated stacks are grouped (csfp1).
//
// Where they go follows where the env's telemetry goes, as a frontend's source
// maps do (frontend_sourcemaps.go):
//
//	hosted observability   the platform registry, <org>/<project>/<app>-symbols:<build>,
//	                       which the control plane's issue grouping reads
//	anything else          .forge/client-symbols/<env>/<app>/<build>/, which
//	                       `forge obs issues` / `obs issue` read for a local backend
//
// `forge obs client-symbols list <env> [app]` lists what is filed.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/clientsymbols"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/symbolicate"
)

const obsClientSymbolsSchema = "forge.obs.client_symbols/v1"

// Seams: tests state the env's render and the registry's answers.
var (
	clientSymbolsRender = RenderKCL
	clientSymbolsBase   = func(ctx context.Context, env string, e *KCLEntities) (string, error) {
		return sourcemapsPushBase(ctx, env, "", "", e)
	}
	clientSymbolsPush        = deploytarget.PushClientSymbolsArtifact
	clientSymbolsTags        = deploytarget.ListClientSymbolsTags
	clientSymbolsDemangle    = symbolicate.XcrunSwiftDemangle
	clientSymbolsDemangleCXX = symbolicate.CxxFilt
)

type obsClientSymbolsOpts struct {
	build      string
	jsonOut    bool
	noDemangle bool
}

func newObsClientSymbolsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "client-symbols",
		Short: "File a mobile app build's dSYMs, R8 mapping, native libraries or source maps, so its crashes read (and group) as source frames",
		Long: `File the debug files of one build of a mobile app (forge.ClientApp), so its
crash and error stacks are symbolicated: dSYMs for iOS (MetricKit crash
diagnostics, crash reports and callStackSymbols), the R8 / ProGuard
mapping.txt for Android and its unstripped NDK libraries (.so) for native
crashes, the bundle's source map for React Native (Hermes, JSC, V8 stacks).

A symbolicated crash groups by WHERE it crashed (its first in-app frames: file
and function, never a line), so every Swift trap is no longer one
EXC_BREAKPOINT issue, and ` + "`obs issue`" + ` shows its frames. A stack whose
frames do not resolve keeps the grouping it had.

  ` + Name() + ` obs client-symbols upload prod corewake-ios --build 412 build/CoreWake.xcarchive/dSYMs
  ` + Name() + ` obs client-symbols upload prod corewake-android --build 412 app/build/outputs/mapping/release/mapping.txt \
      app/build/intermediates/merged_native_libs/release
  ` + Name() + ` obs client-symbols upload prod mobile --build 57 index.android.bundle.map
  ` + Name() + ` obs client-symbols list prod corewake-ios`,
	}
	cmd.AddCommand(newObsClientSymbolsUploadCmd(), newObsClientSymbolsListCmd())
	return cmdutil.StrictGroup(cmd)
}

func newObsClientSymbolsUploadCmd() *cobra.Command {
	var o obsClientSymbolsOpts
	cmd := &cobra.Command{
		Use:   "upload <env> <app> --build <build> <file|dir>...",
		Short: "File one build's debug files",
		Long: `File the debug files of build <build> of app <app> on <env>. <build> is what the
app reports as app.build (iOS: CFBundleVersion; Android: versionCode), or its
service.version when it reports no app.build: the build ` + "`" + Name() + ` obs builds --client` + "`" + ` lists.

Each argument is a .dSYM bundle, a directory of them (an archive's dSYMs), a
dSYM's DWARF file, an unstripped native library (.so, or AGP's .so.dbg: an
NDK build's, with DWARF and a build-id), a directory of them (Gradle's
app/build/intermediates/merged_native_libs/<variant>), an R8 / ProGuard
mapping.txt or a JavaScript source map (file name: the bundle's, plus .map).
Anything else is refused, and so is a stripped library named on its own (one
in a directory is skipped with a warning) and a build over 2 GiB. A second
upload of a build replaces the first.

Where the files go follows the env's telemetry: an env whose observability is
hosted files them in the platform registry (<org>/<project>/<app>-symbols, tag
<build>), where the control plane's issue grouping reads them; any other env
keeps them in .forge/client-symbols/<env>/<app>/<build>/, where ` + "`obs issues`" + `
and ` + "`obs issue`" + ` read them. Swift names are demangled with Xcode's
swift-demangle, C++ names with llvm-cxxfilt or c++filt, when they are on this
machine (--no-demangle skips both).

A release cut files them too: a forge.BuildOutput with a debug ` + "`kind`" + ` and
a ` + "`client_app`" + ` (kcl/schema.k) is filed by ` + "`" + Name() + ` env build <env> --release` + "`" + `
exactly as this command files it.

Exit status: 0 filed; 1 a wrong request (not a debug file, a bad build); 2
could not file (the registry refused, no sign-in).`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 3 {
				return obsbackend.Wrong("name the debug files to file after <env> <app>: a .dSYM (or a folder of them), an unstripped .so (or a folder of them), a mapping.txt or a source map")
			}
			return runObsClientSymbolsUpload(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], args[1], args[2:], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.build, "build", "", "the build the files belong to: what the app reports as app.build (required)")
	f.BoolVar(&o.jsonOut, "json", false, "print a "+obsClientSymbolsSchema+" document")
	f.BoolVar(&o.noDemangle, "no-demangle", false, "do not run swift-demangle or c++filt: frames read their DWARF names")
	_ = cmd.MarkFlagRequired("build")
	return cmd
}

// obsClientSymbolsDoc is the forge.obs.client_symbols/v1 document.
type obsClientSymbolsDoc struct {
	Schema string `json:"schema"`
	OK     bool   `json:"ok"`
	Env    string `json:"env"`
	App    string `json:"app"`
	// Store is "registry" (hosted) or "local".
	Store string `json:"store"`
	// Builds are the filed builds: the one uploaded, or every listed one.
	Builds   []obsClientSymbolsBuild `json:"builds"`
	Warnings []string                `json:"warnings,omitempty"`
}

type obsClientSymbolsBuild struct {
	Build      string                     `json:"build"`
	Repository string                     `json:"repository,omitempty"`
	Tag        string                     `json:"tag,omitempty"`
	Digest     string                     `json:"digest,omitempty"`
	Dir        string                     `json:"dir,omitempty"`
	Files      []symbolicate.ManifestFile `json:"files,omitempty"`
}

const (
	clientSymbolsStoreRegistry = "registry"
	clientSymbolsStoreLocal    = "local"
)

func runObsClientSymbolsUpload(ctx context.Context, stdout, stderr io.Writer, env, app string, inputs []string, o obsClientSymbolsOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !clientsymbols.ValidApp(app) {
		return obsbackend.Wrong("app %q must be lowercase letters, digits, '_', '.' and '-' (as forge.ClientApp.name)", app)
	}
	if !clientsymbols.ValidBuild(o.build) {
		return obsbackend.Wrong("--build %q must be letters, digits, '.', '_', '+' and '-': what the app reports as app.build", o.build)
	}
	doc := obsClientSymbolsDoc{Schema: obsClientSymbolsSchema, Env: env, App: app}
	warn := func(s string) {
		doc.Warnings = append(doc.Warnings, s)
		if !o.jsonOut {
			fmt.Fprintln(stderr, "warning: "+s)
		}
	}
	if apps, err := obsClientAppsLookup(ctx, env); err == nil {
		if _, ok := clientAppOf(apps, app); !ok {
			warn(fmt.Sprintf("env %s declares no forge.ClientApp %q: the files are filed, but its crashes are grouped under that service.name only if the app reports it", env, app))
		}
	}
	opts := clientSymbolsAssembleOptions(!o.noDemangle, warn)
	projectDir := projectDirForKCL()
	entities, renderErr := clientSymbolsRender(ctx, projectDir, env)
	if renderErr != nil {
		return obsbackend.Undetermined("env %s did not render, so where its debug files go is unknown", env).Cause(renderErr)
	}
	store, filed, err := fileClientSymbols(ctx, projectDir, env, entities, clientSymbolsFiling{App: app, Build: o.build, Inputs: inputs, Opts: opts})
	if err != nil {
		return err
	}
	doc.OK, doc.Store, doc.Builds = true, store, []obsClientSymbolsBuild{filed}
	return emitClientSymbols(stdout, doc, o.jsonOut)
}

// clientSymbolsAssembleOptions are the options every filing assembles a
// build with: Swift and C++ names demangled when demangle is set (a tool
// missing on this machine is a warning), warnings to warn.
func clientSymbolsAssembleOptions(demangle bool, warn func(string)) symbolicate.AssembleOptions {
	opts := symbolicate.AssembleOptions{Warn: warn}
	if demangle {
		opts.Demangle = clientSymbolsDemangle()
		opts.DemangleCXX = clientSymbolsDemangleCXX()
	}
	return opts
}

// clientSymbolsFiling is one build's debug files to file.
type clientSymbolsFiling struct {
	App, Build string
	Inputs     []string
	Opts       symbolicate.AssembleOptions
}

// fileClientSymbols files one build's debug files where env's telemetry is
// read: the platform registry for hosted observability, the project's
// .forge/client-symbols/<env>/ otherwise. It is the one filing path: `obs
// client-symbols upload` and a release cut's declared debug outputs
// (release_client_symbols.go) both call it. store is
// clientSymbolsStoreRegistry or clientSymbolsStoreLocal; an error is an
// obsbackend.Error (Wrong: not a debug file, a bad build; Undetermined: the
// registry refused).
func fileClientSymbols(ctx context.Context, projectDir, env string, entities *KCLEntities, f clientSymbolsFiling) (store string, filed obsClientSymbolsBuild, err error) {
	if !sourcemapsHosted(entities) {
		info, err := clientsymbols.ForEnv(projectDir, env).Put(f.App, f.Build, f.Inputs, f.Opts)
		if err != nil {
			return "", filed, clientSymbolsErr(err)
		}
		return clientSymbolsStoreLocal, obsClientSymbolsBuild{Build: f.Build, Dir: info.Dir, Files: info.Manifest.Files}, nil
	}
	repository, tag, err := clientSymbolsRef(ctx, env, f.App, f.Build, entities)
	if err != nil {
		return "", filed, err
	}
	staging, err := os.MkdirTemp("", "forge-client-symbols-")
	if err != nil {
		return "", filed, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	dir := filepath.Join(staging, "build")
	m, err := symbolicate.Assemble(dir, f.App, f.Build, f.Inputs, f.Opts)
	if err != nil {
		return "", filed, clientSymbolsErr(err)
	}
	layer, err := deploytarget.PackClientSymbols(dir)
	if err != nil {
		return "", filed, err
	}
	digest, err := clientSymbolsPush(ctx, repository, tag, deploytarget.ClientSymbolsAnnotations(hostedProjectName(), f.App, f.Build), layer)
	if err != nil {
		return "", filed, obsbackend.Undetermined("filing %s build %s's debug files in %s:%s", f.App, f.Build, repository, tag).Cause(err)
	}
	return clientSymbolsStoreRegistry, obsClientSymbolsBuild{Build: f.Build, Repository: repository, Tag: tag, Digest: digest, Files: m.Files}, nil
}

// clientSymbolsRef is the repository and tag a hosted env files a build in.
func clientSymbolsRef(ctx context.Context, env, app, build string, e *KCLEntities) (string, string, error) {
	tag, err := release.ClientSymbolsTag(build)
	if err != nil {
		return "", "", obsbackend.Wrong("%v", err)
	}
	base, err := clientSymbolsBase(ctx, env, e)
	if err != nil {
		return "", "", obsbackend.Undetermined("resolving the registry env %s files debug files in", env).Cause(err)
	}
	repository, err := release.ClientSymbolsRepository(base, app)
	if err != nil {
		return "", "", obsbackend.Wrong("%v", err)
	}
	return repository, tag, nil
}

// clientSymbolsErr classes an Assemble refusal: a file that is not a debug
// file, or too many of them, is the request's fault.
func clientSymbolsErr(err error) error {
	msg := err.Error()
	if strings.Contains(msg, symbolicate.ErrNotDebugFile.Error()) || strings.Contains(msg, "over the") || strings.Contains(msg, "name one") ||
		strings.Contains(msg, "one mapping.txt") || os.IsNotExist(err) {
		return obsbackend.Wrong("%v", err)
	}
	return obsbackend.Undetermined("filing the debug files").Cause(err)
}

func newObsClientSymbolsListCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "list <env> [app]",
		Short: "List the builds whose debug files are filed",
		Long: `List the builds of each app (or of [app]) whose debug files are filed for
<env>: in the platform registry for a hosted env (it needs [app]), in
.forge/client-symbols/<env>/ otherwise.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			app := ""
			if len(args) == 2 {
				app = args[1]
			}
			return runObsClientSymbolsList(cmd.Context(), cmd.OutOrStdout(), args[0], app, jsonOut)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print a "+obsClientSymbolsSchema+" document")
	return cmd
}

func runObsClientSymbolsList(ctx context.Context, stdout io.Writer, env, app string, jsonOut bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if app != "" && !clientsymbols.ValidApp(app) {
		return obsbackend.Wrong("app %q must be lowercase letters, digits, '_', '.' and '-' (as forge.ClientApp.name)", app)
	}
	projectDir := projectDirForKCL()
	entities, err := clientSymbolsRender(ctx, projectDir, env)
	if err != nil {
		return obsbackend.Undetermined("env %s did not render, so where its debug files are is unknown", env).Cause(err)
	}
	doc := obsClientSymbolsDoc{Schema: obsClientSymbolsSchema, OK: true, Env: env, App: app, Builds: []obsClientSymbolsBuild{}}
	if sourcemapsHosted(entities) {
		if app == "" {
			return obsbackend.Wrong("a hosted env's debug files are listed per app: name the app")
		}
		doc.Store = clientSymbolsStoreRegistry
		repository, _, err := clientSymbolsRef(ctx, env, app, "0", entities)
		if err != nil {
			return err
		}
		tags, err := clientSymbolsTags(ctx, repository)
		if err != nil {
			return obsbackend.Undetermined("listing %s", repository).Cause(err)
		}
		sort.Strings(tags)
		for _, t := range tags {
			doc.Builds = append(doc.Builds, obsClientSymbolsBuild{Build: t, Repository: repository, Tag: t})
		}
		return emitClientSymbols(stdout, doc, jsonOut)
	}
	doc.Store = clientSymbolsStoreLocal
	store := clientsymbols.ForEnv(projectDir, env)
	apps := store.Apps()
	if app != "" {
		apps = []string{app}
	}
	for _, a := range apps {
		builds, err := store.Builds(a)
		if err != nil {
			return err
		}
		for _, b := range builds {
			doc.Builds = append(doc.Builds, obsClientSymbolsBuild{Build: a + "/" + b.Build, Dir: b.Dir, Files: b.Manifest.Files})
		}
	}
	return emitClientSymbols(stdout, doc, jsonOut)
}

func emitClientSymbols(w io.Writer, doc obsClientSymbolsDoc, jsonOut bool) error {
	if jsonOut {
		return writeJSON(w, doc)
	}
	if len(doc.Builds) == 0 {
		fmt.Fprintf(w, "no debug files filed for %s on %s (%s store)\n", orAll(doc.App), doc.Env, doc.Store)
		return nil
	}
	for _, b := range doc.Builds {
		where := b.Dir
		if b.Repository != "" {
			where = b.Repository + ":" + b.Tag
			if b.Digest != "" {
				where += "@" + b.Digest
			}
		}
		fmt.Fprintf(w, "%s build %s  %s\n", orAll(doc.App), b.Build, where)
		for _, f := range b.Files {
			fmt.Fprintf(w, "  %-9s %s%s\n", f.Kind, f.Path, clientSymbolsDetail(f))
		}
	}
	return nil
}

func clientSymbolsDetail(f symbolicate.ManifestFile) string {
	var parts []string
	for _, im := range f.Images {
		parts = append(parts, im.Arch+" "+im.UUID)
	}
	if f.Kind == symbolicate.KindSourceMap && f.Name != "" {
		parts = append(parts, "for "+f.Name)
	}
	if f.Names != "" {
		parts = append(parts, "demangled names")
	}
	if len(parts) == 0 {
		return ""
	}
	return "  (" + strings.Join(parts, ", ") + ")"
}

func orAll(app string) string {
	if app == "" {
		return "every app"
	}
	return app
}
