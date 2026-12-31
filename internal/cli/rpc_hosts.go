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
// service beside its own work. Reading the checkout is left to rpcHostRules, so
// the answer can be stamped with the render (obs_target.go).
func rpcHostsOf(e *KCLEntities) []obsbackend.RPCHost {
	// The registry namespaces forge pushes this env's images to.
	built := map[string]bool{}
	for _, w := range e.Workloads {
		if w.Build.Type != "" && w.Spec.Image != "" {
			built[path.Dir(imageRepository(w.Spec.Image))] = true
		}
	}
	var out []obsbackend.RPCHost
	for _, w := range e.Workloads {
		if !w.LongRunning() || w.OnRuntime(RuntimeBuildOnly) {
			continue
		}
		h := obsbackend.RPCHost{Service: w.Name, Hosted: w.OnRuntime(RuntimeHosted)}
		for _, v := range w.EnvVars() {
			if v.Name == "OTEL_SERVICE_NAME" && v.Value != "" {
				h.Service = v.Value
			}
		}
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
		case b.Type == "" && w.Spec.Image != "":
			// Beside the images forge builds, it may be the project's own,
			// pushed there by another pipeline.
			if repo := imageRepository(w.Spec.Image); len(built) > 0 && !built[path.Dir(repo)] {
				h.Image = repo
			}
		}
		out = append(out, h)
	}
	return out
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
// require this one, or a project in another language. A directory that is
// neither may hold a binary built elsewhere.
func (r rpcHostRules) separateProject(dir, handlerPkg string) bool {
	if dir = path.Clean(dir); dir == "." || path.IsAbs(dir) || strings.HasPrefix(dir, "..") || strings.HasPrefix(handlerPkg+"/", dir+"/") {
		return false
	}
	root := filepath.Join(r.dir, filepath.FromSlash(dir))
	if src, err := os.ReadFile(filepath.Join(root, "go.mod")); err == nil {
		mod, err := modfile.ParseLax("go.mod", src, nil)
		return err == nil && r.module != "" && !slices.ContainsFunc(mod.Require, func(q *modfile.Require) bool { return q.Mod.Path == r.module })
	}
	return slices.ContainsFunc(foreignManifests, func(name string) bool {
		_, err := os.Stat(filepath.Join(root, name))
		return err == nil
	})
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
