package cli

// Which of an env's workloads could run this project's rpc handlers. A handler
// is Go code in this module's internal/handlers/<svc>, so a workload can serve
// its rpc only when its image can hold that package. `forge obs removed-rpcs`
// needs it for the workloads whose metrics are missing: one that could serve
// the rpc may have answered a call nobody recorded, and one that could not (a
// registry, a web console) says nothing about it.

import (
	"context"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/codemod"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/opindex"
)

// rpcHostsOf is every workload the env keeps running, with what its declaration
// says about whose code it runs: a worker or an operator may mount an rpc
// service beside its own work. Raw objects that run an image the env builds are
// among them (manifestHosts). Reading the checkout is left to rpcHostRules, so
// the answer can be stamped with the render (obs_target.go).
func rpcHostsOf(e *KCLEntities) []obsbackend.RPCHost {
	taken := map[string]bool{}
	var out []obsbackend.RPCHost
	for _, w := range e.Workloads {
		if !w.LongRunning() || w.OnRuntime(RuntimeBuildOnly) {
			continue
		}
		h := buildHost(w)
		h.Service, h.Hosted = w.Name, w.OnRuntime(RuntimeHosted)
		for _, v := range w.EnvVars() {
			if v.Name == "OTEL_SERVICE_NAME" && v.Value != "" {
				h.Service = v.Value
			}
		}
		taken[h.Service] = true
		out = append(out, h)
	}
	return append(out, manifestHosts(e, taken)...)
}

// buildHost is what w's build says about the code in its image. An image forge
// does not build says nothing: it may be the project's own, pushed under any
// name by another pipeline.
func buildHost(w WorkloadEntity) obsbackend.RPCHost {
	var h obsbackend.RPCHost
	switch b := w.Build; {
	case w.GoBuild() != nil:
		h.Main = pgoProjectPath(b.Go.Cmd)
	case b.Docker != nil:
		d := b.Docker
		if d.DockerfileSource != nil {
			return h // The selected Dockerfile is not in this checkout.
		}
		h.Dockerfile = pgoProjectPath(d.Dockerfile)
		if h.Dockerfile == "" {
			h.Dockerfile = "Dockerfile"
		}
		switch {
		case d.ContextSource != nil:
			h.Repo = gitSourcePath(d.ContextSource.Repo)
		case d.Stack != "" && d.Stack != "go":
			h.Foreign = true
		case len(d.BuildContexts) == 0:
			h.Context, h.BuildArgs = pgoProjectPath(d.Context), len(d.BuildArgs) > 0
			// A server-rendered frontend's own Dockerfile, usually built
			// from the project root, still builds the frontend.
			if df := pgoProjectPath(d.Dockerfile); d.DockerfileSource == nil && strings.HasPrefix(df, "frontends/") {
				h.Context = path.Dir(df)
			}
		}
	case b.Shell != nil && b.Shell.Source != nil:
		h.Repo = gitSourcePath(b.Shell.Source.Repo)
	case b.Remote != nil:
		h.Repo = gitSourcePath(b.Remote.Source.Repo)
	}
	return h
}

// rpcHostRules decides, from the checkout, whether an RPCHost could serve an
// rpc. Whatever it cannot rule out, could.
type rpcHostRules struct {
	dir    string
	module string // "" when go.mod does not say
	// sharedContexts: forge.yaml hands every docker build named contexts,
	// which may hold any code.
	sharedContexts bool
	// reach is the packages each main package is built from, by its
	// directory. One forge could not follow is absent.
	reach map[string]map[string]bool
}

func newRPCHostRules(dir string) rpcHostRules {
	r := rpcHostRules{dir: dir}
	r.module, _ = codegen.GetModulePath(dir)
	if cfg, err := config.LoadProjectDir(dir); err == nil && cfg != nil {
		r.sharedContexts = len(cfg.Docker.BuildContexts) > 0
	}
	return r
}

// readReach reads, at the commit base, which packages the binaries of hosts are
// built from. base, because the change may be what unmounts the handler. When
// it cannot be read, no binary is ruled out.
func (r *rpcHostRules) readReach(ctx context.Context, base string, hosts []obsbackend.RPCHost) {
	var mains []string
	for _, h := range hosts {
		if h.Main != "" && !slices.Contains(mains, h.Main) {
			mains = append(mains, h.Main)
		}
	}
	if len(mains) > 1 && r.module != "" {
		r.reach, _ = opindex.ImportReach(ctx, r.dir, base, r.module, mains)
	}
}

// servers are the hosts that could run the handler in handlerPkg. When the
// code of one of the env's binaries contains it, the binaries whose code does
// not are out.
func (r rpcHostRules) servers(hosts []obsbackend.RPCHost, handlerPkg string) []obsbackend.RPCHost {
	var out []obsbackend.RPCHost
	built := false
	for _, h := range hosts {
		if r.mayServe(h, handlerPkg) {
			out = append(out, h)
			built = built || r.reach[h.Main][handlerPkg]
		}
	}
	if !built {
		return out
	}
	return slices.DeleteFunc(out, func(h obsbackend.RPCHost) bool {
		reach, known := r.reach[h.Main]
		return known && !reach[handlerPkg]
	})
}

// mayServe reports whether h's image could hold the handler in handlerPkg, a
// project-relative directory. "" is an rpc whose handler was not found in this
// checkout, which anything may serve.
func (r rpcHostRules) mayServe(h obsbackend.RPCHost, handlerPkg string) bool {
	switch {
	case handlerPkg == "":
		return true
	case h.Foreign:
		return false
	case h.Repo != "":
		// A module path on another host (a vanity one) says nothing about
		// which repository it is in.
		module, repo := strings.ToLower(r.module), strings.ToLower(h.Repo)
		return pathHost(module) != pathHost(repo) || strings.HasPrefix(module+"/", repo+"/")
	case h.Context != "" && !r.sharedContexts:
		return !r.separateProject(h, handlerPkg)
	}
	return true
}

func pathHost(p string) string {
	host, _, _ := strings.Cut(p, "/")
	return host
}

// foreignManifests mark a directory as a project in another language.
var foreignManifests = []string{"package.json", "pyproject.toml", "requirements.txt", "Gemfile", "Cargo.toml", "composer.json", "pom.xml"}

// separateProject reports whether h's docker build context, a
// project-relative directory, holds a project of its own that cannot contain
// handlerPkg: it does not reach the package, and is a Go module that does not
// require this one, only such modules side by side, or a project in another
// language. A directory that is none of them may hold a binary built elsewhere.
func (r rpcHostRules) separateProject(h obsbackend.RPCHost, handlerPkg string) bool {
	dir := path.Clean(h.Context)
	if dir == "." || path.IsAbs(dir) || strings.HasPrefix(dir, "..") || strings.HasPrefix(handlerPkg+"/", dir+"/") {
		return false
	}
	df := path.Clean(h.Dockerfile)
	if h.Dockerfile == "" || path.IsAbs(df) || df == ".." || strings.HasPrefix(df, "../") {
		return false
	}
	dockerfile := filepath.Join(r.dir, filepath.FromSlash(df))
	if _, err := os.ReadFile(dockerfile); err != nil {
		return false
	}
	// A recipe outside the context can inherit or fetch the server regardless
	// of the language or modules found in the context.
	if !strings.HasPrefix(df, dir+"/") && (h.BuildArgs || !r.codelessDockerfile(dockerfile)) {
		return false
	}
	root := filepath.Join(r.dir, filepath.FromSlash(dir))
	if isModule, separate := r.separateModule(root); isModule {
		return separate
	}
	return (!h.BuildArgs && r.codelessDockerfile(dockerfile) && r.onlySeparateModules(root, h.BuildArgs)) || slices.ContainsFunc(foreignManifests, func(name string) bool {
		_, err := os.Stat(filepath.Join(root, name))
		return err == nil
	})
}

// separateModule reports whether dir is a Go module, and whether that module
// does not require the project's.
func (r rpcHostRules) separateModule(dir string) (isModule, separate bool) {
	src, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false, false
	}
	mod, err := modfile.ParseLax("go.mod", src, nil)
	return true, err == nil && r.module != "" && !slices.ContainsFunc(mod.Require, func(q *modfile.Require) bool { return q.Mod.Path == r.module })
}

// onlySeparateModules reports whether dir holds separate modules and nothing
// else that could carry the project's code: plugins, their builder manifest and
// a Dockerfile that brings in none (codelessDockerfile). buildArgs is
// RPCHost.BuildArgs. A directory that is no module counts as carrying the
// code, build output (_build) included.
func (r rpcHostRules) onlySeparateModules(dir string, buildArgs bool) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	found := false
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		switch {
		case e.IsDir():
			if _, separate := r.separateModule(p); !separate {
				return false
			}
			found = true
		case !e.Type().IsRegular():
			return false
		case dockerfileName.MatchString(e.Name()):
			if buildArgs || !r.codelessDockerfile(p) {
				return false
			}
		case !r.codeless(p):
			return false
		}
	}
	return found
}

// codeless reports whether the file at p, beside separate modules, cannot
// bring the project's code into an image: an ignore file, Markdown,
// or YAML that does not name the project's module (a collector's
// builder manifest pulls in the modules it names). A path below the module may
// be a module of its own, so it does not count as naming it.
func (r rpcHostRules) codeless(p string) bool {
	name := filepath.Base(p)
	switch ext := filepath.Ext(name); {
	case name == ".dockerignore", ext == ".md":
		return true
	case ext == ".yaml", ext == ".yml":
		src, err := os.ReadFile(p)
		return err == nil && !regexp.MustCompile(regexp.QuoteMeta(r.module)+`([^\w./~-]|$)`).Match(src)
	}
	return false
}

var (
	// dockerfileName matches the names a Dockerfile goes by.
	dockerfileName = regexp.MustCompile(`(?i)^(Dockerfile|Containerfile)(\.|$)|\.Dockerfile$`)
	// dockerfileFetch matches an instruction that downloads something.
	dockerfileFetch = regexp.MustCompile(`(?i)://|git@|\b(wget|curl|git|scp|sftp|ftp|rsync)\b`)
	// dockerfileFrom matches the image or stage a COPY or a RUN mount reads.
	dockerfileFrom = regexp.MustCompile(`(?i)(?:--|[=,])from=([^\s,]+)`)
	// plainImages are official Docker Hub images that hold a toolchain or a
	// distribution and no application.
	plainImages = []string{"alpine", "busybox", "debian", "golang", "ubuntu"}
)

// codelessDockerfile reports whether the Dockerfile at p, beside separate
// modules, brings none of the project's code into its image. Any other image
// it starts from or copies out of may be the project's server, so each must be
// a plain one; and it neither names the project's module nor downloads
// anything.
func (r rpcHostRules) codelessDockerfile(p string) bool {
	src, err := os.ReadFile(p)
	if err != nil || r.module == "" || strings.Contains(strings.ToLower(string(src)), strings.ToLower(r.module)) {
		return false
	}
	args, stages, from := map[string]string{}, map[string]bool{}, false
	plain := func(image string) bool { return stages[strings.ToLower(image)] || plainImage(image) }
	for _, in := range codemod.DockerfileInstructions(string(src)) {
		if dockerfileFetch.MatchString(in) {
			return false
		}
		fields := strings.Fields(in)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "ARG":
			// Only an argument before the first FROM is seen by a FROM.
			if !from {
				maps.Copy(args, dockerKV(strings.TrimSpace(in[len("ARG"):])))
			}
		case "FROM":
			from = true
			fields = slices.DeleteFunc(fields[1:], func(f string) bool { return strings.HasPrefix(f, "--") })
			if len(fields) == 0 || !plain(expandDockerVars(fields[0], args)) {
				return false
			}
			if len(fields) == 3 && strings.EqualFold(fields[1], "AS") {
				stages[strings.ToLower(fields[2])] = true
			}
		default:
			for _, m := range dockerfileFrom.FindAllStringSubmatch(in, -1) {
				if _, err := strconv.Atoi(m[1]); err != nil && !plain(m[1]) {
					return false
				}
			}
		}
	}
	return from
}

// plainImage reports whether ref is scratch, a distroless image, or one of
// plainImages from Docker Hub. A library/ path alone does not prove that a
// different registry mirrors official images.
func plainImage(ref string) bool {
	if ref == "scratch" {
		return true
	}
	repo := canonicalRepository(ref)
	return strings.HasPrefix(repo, "gcr.io/distroless/") ||
		(path.Dir(repo) == "index.docker.io/library" && slices.Contains(plainImages, path.Base(repo)))
}

// ciEnvServesRPCs reports whether the env runs a workload that could serve the
// rpcs of the project at projectDir, however it is built and whatever its PGO:
// the envs proto-breaking.yml may ask whether a removed rpc is still called.
func ciEnvServesRPCs(projectDir string, e *KCLEntities) bool {
	if len(projectCmdBinaries(projectDir)) == 0 {
		return false // no Go binary to serve them: a site, an adopted app
	}
	rules := newRPCHostRules(projectDir)
	return slices.ContainsFunc(rpcHostsOf(e), func(h obsbackend.RPCHost) bool { return rules.mayServe(h, "internal/handlers") })
}
