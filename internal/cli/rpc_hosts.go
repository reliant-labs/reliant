package cli

// Which of an env's workloads could run this project's rpc handlers. A handler
// is Go code in this module's internal/handlers/<svc>, so a workload can serve
// its rpc only when its image can hold that package. `forge obs removed-rpcs`
// needs it for the workloads whose metrics are missing: one that could serve
// the rpc may have answered a call nobody recorded, and one that could not (a
// registry, a web console) says nothing about it.

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/reliant-labs/forge/internal/codegen"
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
		switch {
		case d.ContextSource != nil:
			h.Repo = gitSourcePath(d.ContextSource.Repo)
		case d.Stack != "" && d.Stack != "go":
			h.Foreign = true
		case len(d.BuildContexts) == 0:
			h.Context = pgoProjectPath(d.Context)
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
		return !r.separateProject(h.Context, handlerPkg)
	}
	return true
}

func pathHost(p string) string {
	host, _, _ := strings.Cut(p, "/")
	return host
}

// foreignManifests mark a directory as a project in another language.
var foreignManifests = []string{"package.json", "pyproject.toml", "requirements.txt", "Gemfile", "Cargo.toml", "composer.json", "pom.xml"}

// separateProject reports whether the docker build context at the
// project-relative dir holds a project of its own that cannot contain
// handlerPkg: it does not reach the package, and is a Go module that does not
// require this one, only such modules side by side, or a project in another
// language. A directory that is none of them may hold a binary built elsewhere.
func (r rpcHostRules) separateProject(dir, handlerPkg string) bool {
	if dir = path.Clean(dir); dir == "." || path.IsAbs(dir) || strings.HasPrefix(dir, "..") || strings.HasPrefix(handlerPkg+"/", dir+"/") {
		return false
	}
	root := filepath.Join(r.dir, filepath.FromSlash(dir))
	if isModule, separate := r.separateModule(root); isModule {
		return separate
	}
	return r.onlySeparateModules(root) || slices.ContainsFunc(foreignManifests, func(name string) bool {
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
// else that could carry the project's code: plugins and their builder manifest.
// A Dockerfile may inherit the project's server image, so it is not evidence
// of separation. A directory that is no module counts as carrying the code,
// build output (_build) included.
func (r rpcHostRules) onlySeparateModules(dir string) bool {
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
		case !e.Type().IsRegular() || !r.codeless(p):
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
