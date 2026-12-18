package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/generator"
)

// `forge project new --kind service --beside <dir>` — the strangler path.
//
// The service scaffold writes a forge-native Go project; --beside names a
// legacy app it does not replace yet (a Dockerfile, or a compose service it
// builds), read the way --kind app reads it (detectApp). Its workloads are
// declared in the Go project's deploy/kcl beside `_api`: in workloads.k, and
// bound in every env — hosted on Reliant Cloud in a deployed env, sharing the
// env's managed database; on the host or through its compose file in dev. So
// one `forge env deploy` ships both, and services move from the legacy app to
// the Go project one at a time.
//
// The legacy app is a directory inside the project (--beside legacy): not
// the root, whose ./Dockerfile is the Go project's image, and not outside it
// (--beside ..), because a DockerBuild context must lie inside the project.

// newBesideFlag is --beside for the `project new` run in progress.
var newBesideFlag string

// besideDetection is the legacy app --beside declares, its paths relative to
// the Go project's root.
type besideDetection struct {
	// rel is --beside relative to the project root, slash-separated.
	rel string
	det *appDetection
}

// besideLayoutHint is the layout --beside supports, and the way out.
func besideLayoutHint() string {
	return "keep the legacy app in a directory of the project (git mv it into legacy/, then --beside legacy); " +
		"to deploy the legacy app alone, adopt it as it is: " + Name() + " project new --in-place --kind app"
}

// hasForeignRootDockerfile reports a root Dockerfile with no Go module beside
// it: another app's, which the Go project's image (always ./Dockerfile) would
// build in place of the Go server.
func hasForeignRootDockerfile(root string) bool {
	return fileExists(filepath.Join(root, "Dockerfile")) && !fileExists(filepath.Join(root, "go.mod"))
}

func foreignRootDockerfileProblem(root string) string {
	return fmt.Sprintf("%s has a Dockerfile and no Go module: the Go project's image builds from ./Dockerfile, so it would build that one. Nothing was written", root)
}

// foreignDockerfileHint is the fix for a Go service scaffold in place over
// another app's root Dockerfile: grow the Go project beside the app, adopt the
// app as it is, or replace the Dockerfile with forge's.
func foreignDockerfileHint() string {
	return "to grow Go services beside the app, move it into a directory of the project (git mv it into legacy/, then --beside legacy); " +
		"to deploy the app alone, adopt it as it is: " + Name() + " project new --in-place --kind app; " +
		"to replace ./Dockerfile with forge's Go one, add --force"
}

// reservedBesideNames are workload names the Go project's own envs use.
var reservedBesideNames = map[string]bool{"api": true, "migrate": true}

// detectBeside reads the legacy app at --beside (relative to the project root
// targetPath) and renames and re-roots its workloads for the Go project's
// deploy/kcl. Nothing is written.
func detectBeside(targetPath, beside, project string) (*besideDetection, error) {
	abs := filepath.Clean(filepath.Join(targetPath, filepath.FromSlash(beside)))
	if filepath.IsAbs(beside) {
		abs = filepath.Clean(beside)
	}
	rel, err := filepath.Rel(targetPath, abs)
	if err != nil {
		return nil, err
	}
	rel = filepath.ToSlash(rel)
	switch {
	case rel == ".":
		return nil, cliutil.UserErr("forge project new --beside",
			"--beside names the project root itself: the Go project's image builds from ./Dockerfile, so the legacy app cannot be at its root", "",
			besideLayoutHint())
	case rel == ".." || strings.HasPrefix(rel, "../"):
		return nil, cliutil.UserErr("forge project new --beside",
			fmt.Sprintf("--beside %s is outside the project: forge builds an image only from a context inside the project root", beside), "",
			besideLayoutHint())
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		return nil, cliutil.UserErr("forge project new --beside",
			fmt.Sprintf("--beside %s: %s is not a directory", beside, abs), "",
			"name the legacy app's directory, relative to the new project's root (legacy, or ..)")
	}
	if !hasAppToAdopt(abs) {
		return nil, cliutil.UserErr("forge project new --beside",
			fmt.Sprintf("--beside %s: %s has no Dockerfile (at its root or in a top-level directory) and no compose service with a build. Nothing was written", beside, abs), "",
			"--beside declares an app forge can build from its Dockerfile; add one, or leave --beside out and declare the app later")
	}
	det, err := detectApp(abs, project, false)
	if err != nil {
		return nil, cliutil.WrapUserErr("forge project new --beside", "could not read the legacy app in "+abs, "",
			"fix what the error names, or write its workloads by hand from "+Name()+" skill load adopt/deploy", err)
	}
	reroot := func(p string) string {
		if p == "" {
			return rel
		}
		return filepath.ToSlash(filepath.Join(rel, p))
	}

	// Names: the legacy app's, prefixed so they never meet the Go project's
	// (`api`, `migrate`) — the directory's name alone for a one-workload app.
	prefix := workloadName(filepath.Base(abs))
	if reservedBesideNames[prefix] || prefix == project {
		prefix = "legacy"
	}
	renamed := map[string]string{}
	for i := range det.spec.Workloads {
		w := &det.spec.Workloads[i]
		name := prefix
		if len(det.spec.Workloads) > 1 {
			name = prefix + "-" + w.Name
		}
		renamed[w.Name] = name
		if w.Build != nil {
			w.Image = name
			w.Build.Dockerfile = reroot(w.Build.Dockerfile)
			w.Build.Context = reroot(w.Build.Context)
		}
		w.Name, w.Ident = name, workloadIdent(name)
		w.DevDir = reroot(w.DevDir)
	}
	if m := det.spec.Migrate; m != nil {
		m.Workload = renamed[m.Workload]
	}
	for i := range det.spec.DevOnly {
		det.spec.DevOnly[i].Name = prefix + "-" + det.spec.DevOnly[i].Name
	}
	if det.spec.ComposeFile != "" {
		det.spec.ComposeFile = reroot(det.spec.ComposeFile)
	}
	return &besideDetection{rel: rel, det: det}, nil
}

// envDeclaresManagedDB matches a deployed env's `_db = forge.ManagedDatabase`.
var envDeclaresManagedDB = regexp.MustCompile(`(?m)^_db = forge\.ManagedDatabase\b`)

// envDeclaresDevDatabaseURL matches dev's `_database_url = …`.
var envDeclaresDevDatabaseURL = regexp.MustCompile(`(?m)^_database_url = `)

// besideEnvOf reads what env's main.k declares that a legacy binding uses.
func besideEnvOf(targetPath, env string) generator.BesideEnv {
	raw, _ := os.ReadFile(filepath.Join(targetPath, "deploy", "kcl", env, "main.k")) //nolint:gosec // the project's own env
	content := codegen.StripKCLProse(string(raw))
	if env == codegen.DevEnvName {
		be := generator.BesideEnv{Dev: true}
		if envDeclaresDevDatabaseURL.MatchString(content) {
			be.Database = "_database_url"
		}
		return be
	}
	be := generator.BesideEnv{}
	if envDeclaresManagedDB.MatchString(content) {
		be.Database = "forge.DatabaseRef {name = _db.name}"
	}
	return be
}

// projectEnvs are the envs deploy/kcl declares (a main.k each), dev first.
func projectEnvs(targetPath string) []string {
	entries, err := os.ReadDir(filepath.Join(targetPath, "deploy", "kcl"))
	if err != nil {
		return nil
	}
	var envs []string
	for _, e := range entries {
		if e.IsDir() && fileExists(filepath.Join(targetPath, "deploy", "kcl", e.Name(), "main.k")) {
			if e.Name() == codegen.DevEnvName {
				envs = append([]string{e.Name()}, envs...)
				continue
			}
			envs = append(envs, e.Name())
		}
	}
	return envs
}

// applyBeside declares the legacy app in the service scaffold's deploy/kcl:
// each workload (and its migration job) in workloads.k, and a binding line
// in every env. It returns what it could not do, to print.
func applyBeside(targetPath string, b *besideDetection) (notes []string, err error) {
	spec := b.det.spec
	for _, d := range generator.BesideDeclarations(spec) {
		applied, err := codegen.AppendWorkloadDeclaration(targetPath, d.Name, d.Ident, d.Stanza)
		if err != nil {
			return nil, err
		}
		if !applied {
			notes = append(notes, fmt.Sprintf("deploy/kcl/workloads.k: %s was not declared (already declared, or its ALL list could not be found); add:\n%s", d.Name, d.Stanza))
		}
	}
	for _, env := range projectEnvs(targetPath) {
		lines, envNotes := generator.BesideBindings(spec, besideEnvOf(targetPath, env))
		for _, n := range envNotes {
			notes = append(notes, fmt.Sprintf("deploy/kcl/%s/main.k: %s", env, n))
		}
		for _, line := range lines {
			ref := ""
			if f := strings.Fields(line); len(f) > 0 && strings.HasPrefix(f[0], "wl.") {
				ref = f[0]
			}
			applied, err := codegen.AppendEnvWorkloadLine(targetPath, env, ref, line)
			if err != nil {
				return nil, err
			}
			if !applied {
				notes = append(notes, fmt.Sprintf("deploy/kcl/%s/main.k: add to `_workloads`:\n%s", env, line))
			}
		}
	}
	return notes, nil
}

// printBesideSummary prints what --beside found and declares.
func printBesideSummary(b *besideDetection) {
	fmt.Printf("\nBeside it, the legacy app in %s/ (--beside), as --kind app reads it:\n", b.rel)
	for _, w := range b.det.spec.Workloads {
		desc := fmt.Sprintf("  - workload %s (%s)", w.Name, w.Kind)
		if w.Build != nil {
			desc += ": builds " + w.Build.Dockerfile
		} else {
			desc += ": image " + w.Image
		}
		if w.Port > 0 {
			desc += fmt.Sprintf(", port %d", w.Port)
		}
		fmt.Println(desc)
	}
	if b.det.spec.Migrate != nil {
		fmt.Printf("  - job %s: %s, before every rollout\n", generator.BesideMigrateName(b.det.spec), strings.Join(b.det.spec.Migrate.Command, " "))
	}
	fmt.Println("  Declared in deploy/kcl/workloads.k and bound in every env beside `_api`: hosted on Reliant Cloud (sharing the env's managed database), and in dev " +
		map[bool]string{true: "through " + b.det.spec.ComposeFile, false: "as host processes"}[b.det.spec.ComposeFile != ""] + ".")
	for _, a := range b.det.assumed {
		fmt.Println("  - assumed: " + a)
	}
	for _, s := range b.det.skipped {
		fmt.Println("  - left out: " + s)
	}
}
