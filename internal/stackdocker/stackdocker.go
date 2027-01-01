// Package stackdocker renders the Dockerfile (and .dockerignore) forge
// maintains for a detected stack, so a server unit with no Dockerfile of its
// own still builds into an image Reliant Cloud can run.
//
// [Render] takes a [stackdetect.Unit] whose Build.Kind is "template" and
// returns the file for its Build.Template (one of [Templates]) with the
// unit's directory as the build context: pinned base image tags, dependency
// manifests copied before the source, BuildKit cache mounts for the package
// manager, a non-root runtime user, `ENV PORT` and `EXPOSE` on the port the
// platform probes. Every guess a file encodes (a port nothing declares, a
// start command the framework conventionally uses, a missing lockfile) comes
// back in [Rendered.Assumptions], for the review list `forge project detect`
// prints.
//
// The templates are plain text/template files under templates/. A stack is
// claimed as hosted zero-config (stackdetect's hosted_templates.go) only
// when TestTemplatesBuildAndServe builds its fixture under testdata/ with
// `docker build` and gets HTTP 200 from the running container.
//
//forge:exclude-contract: a pure renderer from a detected unit to file bytes; nothing substitutes it and its only collaborator is the filesystem
package stackdocker

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/reliant-labs/forge/internal/stackdetect"
)

//go:embed templates/*.tmpl
var templateFS embed.FS

// Pinned base images. A tag names a major/minor line, never `latest`. Rust's
// names the major alone: only its newest release gets fixes, a new one comes
// every six weeks, and 1.x stays able to build what an older 1.x built.
const (
	nodeImage     = "node:22-alpine"
	pythonImage   = "python:3.12-slim"
	rubyDefault   = "3.3"
	goRuntime     = "alpine:3.24"
	rustDefault   = "1"
	rustRuntime   = "debian:bookworm-slim"
	defaultPort   = 8080
	goLatestMinor = "1.27" // the newest golang:<minor>-alpine tag on Docker Hub
	// goOldestMinor is the oldest line the Go project still fixes: it supports
	// the two newest (go.dev/doc/devel/release). Raise both with a new release.
	goOldestMinor = "1.26"
)

// Rendered is the build input forge maintains for one unit.
type Rendered struct {
	// Template is the stack template id (one of [Templates]).
	Template string
	// Dockerfile is the Dockerfile, to be built with the unit's directory as
	// the context.
	Dockerfile []byte
	// Dockerignore is the ignore file for that context. BuildKit reads it
	// from beside the Dockerfile when named <Dockerfile>.dockerignore.
	Dockerignore []byte
	// Port is the port the image listens on: `ENV PORT=<n>` and `EXPOSE <n>`.
	Port int
	// Assumptions is each guess the file encodes, one sentence each.
	Assumptions []string
}

// Templates lists the stack template ids, sorted: the same set as
// [stackdetect.DockerTemplates].
func Templates() []string { return stackdetect.DockerTemplates() }

// Render is forge's Dockerfile and .dockerignore for unit u of the repository
// at root; the build context is u.Dir. The error names what is missing (no
// template, several Go mains, an unsupported package manager).
func Render(root string, u stackdetect.Unit) (Rendered, error) {
	if u.Build.Kind != stackdetect.BuildTemplate {
		return Rendered{}, fmt.Errorf("unit %q has build kind %q, not %q: forge maintains a Dockerfile only for a template build", u.Dir, u.Build.Kind, stackdetect.BuildTemplate)
	}
	id := u.Build.Template
	build, ok := builders[id]
	if !ok {
		return Rendered{}, fmt.Errorf("unit %q: no Dockerfile template %q (have %s)", u.Dir, id, strings.Join(Templates(), ", "))
	}
	dir := filepath.Join(root, filepath.FromSlash(u.Dir))
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return Rendered{}, fmt.Errorf("unit %q: %s is not a directory", u.Dir, dir)
	}
	in := &input{unit: u, dir: dir}
	data, err := build(in)
	if err != nil {
		return Rendered{}, fmt.Errorf("unit %q (%s): %w", u.Dir, id, err)
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, id+".Dockerfile.tmpl", data); err != nil {
		return Rendered{}, fmt.Errorf("unit %q (%s): render: %w", u.Dir, id, err)
	}
	return Rendered{
		Template:     id,
		Dockerfile:   compact(buf.Bytes()),
		Dockerignore: dockerignore(id, in),
		Port:         in.port,
		Assumptions:  in.assumptions,
	}, nil
}

// builders turns a unit into the data its template renders, per template id.
var builders = map[string]func(*input) (any, error){
	"nextjs":    nodeBuilder("nextjs"),
	"remix":     nodeBuilder("remix"),
	"sveltekit": nodeBuilder("sveltekit"),
	"nuxt":      nodeBuilder("nuxt"),
	"astro":     nodeBuilder("astro"),
	"node":      nodeBuilder("node"),
	"django":    pythonBuilder("django"),
	"fastapi":   pythonBuilder("fastapi"),
	"flask":     pythonBuilder("flask"),
	"python":    pythonBuilder("python"),
	"rails":     rubyBuilder("rails"),
	"ruby":      rubyBuilder("ruby"),
	"go":        buildGo,
	"rust":      buildRust,
}

var tmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"json": jsonString,
	"join": strings.Join,
}).ParseFS(templateFS, "templates/*.tmpl"))

// input is what a builder reads about the unit, and the guesses it records.
type input struct {
	unit        stackdetect.Unit
	dir         string // absolute path of the build context
	port        int
	assumptions []string
}

func (in *input) assume(format string, args ...any) {
	in.assumptions = append(in.assumptions, fmt.Sprintf(format, args...))
}

func (in *input) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(in.dir, filepath.FromSlash(rel)))
	return err == nil
}

func (in *input) read(rel string) string {
	raw, err := os.ReadFile(filepath.Join(in.dir, filepath.FromSlash(rel))) //nolint:gosec // the repo's own source
	if err != nil {
		return ""
	}
	return string(raw)
}

// firstExisting is the first of rels that exists in the context, "" for none.
func (in *input) firstExisting(rels ...string) string {
	for _, r := range rels {
		if in.exists(r) {
			return r
		}
	}
	return ""
}

// resolvePort fixes the port the image declares: the detected one, else a
// default that is recorded as a guess.
func (in *input) resolvePort() int {
	rt := in.unit.Runtime
	switch {
	case rt.Port <= 0:
		in.port = defaultPort
		in.assume("no port detected: the image sets PORT=%d and exposes it", defaultPort)
	case rt.PortSource == stackdetect.PortGuess:
		in.port = rt.Port
		in.assume("port %d is the framework's conventional port, read from nothing in the repository: the image sets PORT=%d and exposes it", rt.Port, rt.Port)
	default:
		in.port = rt.Port
	}
	return in.port
}

// jsonString is s as a JSON string literal (Dockerfile exec-form element),
// without HTML escaping.
func jsonString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSpace(b.String())
}

// execForm is args as a Dockerfile exec-form JSON array.
func execForm(args ...string) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = jsonString(a)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

var (
	shellMeta  = regexp.MustCompile(`[^A-Za-z0-9_@%+=:,./\-\s]`)
	envPrefix  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	compoundRE = regexp.MustCompile(`&&|\|\||;|\|`)
)

// shellCmd is the exec-form CMD running command through the shell, with exec
// where it can (the process then receives the container's signals) and $PORT
// expanding.
func shellCmd(command string) string {
	command = strings.TrimSpace(command)
	if !envPrefix.MatchString(command) && !compoundRE.MatchString(command) {
		command = "exec " + command
	}
	return execForm("sh", "-c", command)
}

// plainCmd is command as exec-form words when it is only words (no quoting,
// expansion, redirection or chaining), else through the shell.
func plainCmd(command string) string {
	if shellMeta.MatchString(command) || envPrefix.MatchString(strings.TrimSpace(command)) {
		return shellCmd(command)
	}
	return execForm(strings.Fields(command)...)
}

var blankRuns = regexp.MustCompile(`\n{3,}`)

// compact collapses the blank-line runs template actions leave behind.
func compact(b []byte) []byte {
	b = blankRuns.ReplaceAll(b, []byte("\n\n"))
	return append(bytes.TrimRight(b, "\n"), '\n')
}
