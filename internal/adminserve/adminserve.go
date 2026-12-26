// Package adminserve answers which of an env's workloads serve the admin
// actions a project declares ((forge.v1.method).admin): the join of the
// generated manifest (gen/forge_admin_actions/, pkg/adminaction) with the
// service catalog (gen/forge_service_catalog.json, pkg/servicecatalog).
//
// An action names its proto service. The catalog names, for each process of
// the module's binary (a `//forge:root`, run by its command path: `server`,
// `server api`), the services its route sets serve. A project that composes
// its servers by hand has no roots and so no generated catalog; it declares
// its processes in forge.processes.yaml ([DeclaredPath]), decoded into the
// same catalog. A workload runs a
// process when it runs the module's binary with that command path as its
// args, the rule the dashboards join processes to workloads by
// (internal/cli processesForWorkloads).
//
// Two consumers, one rule:
//
//   - every KCL render forge drives binds [DArgName] ([DArg]), so the render
//     gives the internal admin listener's port, env and key volume only to
//     the workloads that serve at least one action (kcl/render.k
//     _admin_serves);
//   - the release shape records, for each action, the one workload that
//     serves it (internal/cli adminActionsManifestFor, via [Project.Serves]).
//
// The KCL half restates [Workload.Binary] and [Project.Serves] in KCL; the
// two are rendered against each other (internal/cli
// TestAdminServeAgreesWithKCL) and checked again at every shape projection.
//
//forge:exclude-contract: a pure join over generated files; its exported methods are the Project and Workload records' derivations (Binding, Serves, Binary, RunsAdminListener), and nothing substitutes them
package adminserve

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/servicecatalog"
)

// DArgName is the render option (`-D forge_admin_serves=<json>`) carrying a
// [Binding]. Reserved: forge derives it (internal/kcloptions).
const DArgName = "forge_admin_serves"

// Binding is [DArgName]'s value: the module's binary and the command paths of
// its processes that serve at least one admin action. A workload serves one
// when it is a forge-built service on a cluster or hosted runtime that runs
// Binary with one of Commands as its args.
type Binding struct {
	Binary   string     `json:"binary"`
	Commands [][]string `json:"commands"`
}

// Project is what a project's generated code says about its admin actions.
type Project struct {
	// Manifest is the project's whole manifest (adminaction.ReadManifest).
	Manifest adminaction.Manifest
	// Found is false when the project declares no action: Manifest is then
	// empty and Catalog unread.
	Found bool
	// Catalog is the project's service catalog, read only when it declares
	// an action.
	Catalog servicecatalog.Catalog
	// Binary is the module's binary, the one the catalog's processes run:
	// forge.yaml's name, else the project directory's.
	Binary string
}

// Load reads projectDir's manifest and, when it declares an action, its
// service catalog: the generated one (`forge generate` composes it for a
// project whose processes are `//forge:root`s), else the processes the
// project declares by hand in [DeclaredPath]. When both exist the roots win:
// the generated catalog is derived from the code that runs, so a declaration
// beside it can only drift from it (forgeconv-admin-processes reports it as
// ignored). A manifest or a catalog that does not decode, and a project that
// declares actions but neither has a catalog nor declares its processes, are
// errors naming the file.
func Load(projectDir string) (Project, error) {
	m, found, err := adminaction.ReadManifest(os.DirFS(projectDir))
	if err != nil {
		return Project{}, err
	}
	p := Project{Manifest: m, Found: found && len(m.Actions) > 0}
	if !p.Found {
		return p, nil
	}
	raw, err := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(servicecatalog.GeneratedPath)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c, declared, derr := ReadDeclared(projectDir)
		if derr != nil {
			return Project{}, derr
		}
		if !declared {
			return Project{}, fmt.Errorf("the project declares admin actions but nothing says which process serves each: it has no %s (`forge generate` writes it for a project whose processes are //forge:root structs) and no %s (where a project that composes its servers by hand declares them; forge skill load api-admin)", servicecatalog.GeneratedPath, DeclaredPath)
		}
		p.Catalog = c
	case err != nil:
		return Project{}, err
	default:
		if p.Catalog, err = servicecatalog.Decode(raw); err != nil {
			return Project{}, fmt.Errorf("%s: %w", servicecatalog.GeneratedPath, err)
		}
	}
	p.Binary = BinaryName(projectDir)
	return p, nil
}

// BinaryName is the module's binary: forge.yaml's name (the binary forge
// generate builds the composition roots into), else projectDir's base name.
func BinaryName(projectDir string) string {
	if data, err := os.ReadFile(filepath.Join(projectDir, "forge.yaml")); err == nil {
		var meta struct {
			Name string `yaml:"name"`
		}
		if yaml.Unmarshal(data, &meta) == nil && strings.TrimSpace(meta.Name) != "" {
			return strings.TrimSpace(meta.Name)
		}
	}
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		return filepath.Base(projectDir)
	}
	return filepath.Base(abs)
}

// actionServices is the set of services that declare an action.
func (p Project) actionServices() map[string]bool {
	out := map[string]bool{}
	for _, a := range p.Manifest.Actions {
		out[a.Service] = true
	}
	return out
}

// Binding is the project's [Binding]: the command paths of the processes
// serving at least one action, sorted. Its Commands are empty (never nil)
// when the project declares none.
func (p Project) Binding() Binding {
	b := Binding{Binary: p.Binary, Commands: [][]string{}}
	if !p.Found {
		return b
	}
	services := p.actionServices()
	seen := map[string]bool{}
	for _, proc := range p.Catalog.Processes {
		if !slices.ContainsFunc(proc.Serves, func(s servicecatalog.Serve) bool { return services[s.Service] }) {
			continue
		}
		key := strings.Join(proc.Command, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		b.Commands = append(b.Commands, append([]string{}, proc.Command...))
	}
	slices.SortFunc(b.Commands, func(x, y []string) int { return strings.Compare(strings.Join(x, "\x00"), strings.Join(y, "\x00")) })
	return b
}

// Workload is what the join reads of one env workload, as the render records
// it.
type Workload struct {
	Name string
	// Kind is the workload kind (service, worker, …).
	Kind string
	// Built is true when forge builds the workload (a Build of any type).
	Built bool
	// GoCmd is a GoBuild's cmd ("./cmd/acme"), "" for any other build.
	GoCmd string
	// Runtime is the runtime type (cluster, hosted, host, …).
	Runtime string
	// Command and Args are the workload's container command and args.
	Command []string
	Args    []string
}

// Binary is the executable w runs: its command's, else its GoBuild's
// package name, else "" (forge cannot tell). kcl/render.k _admin_binary is
// the same rule.
func (w Workload) Binary() string {
	if len(w.Command) > 0 {
		return commandBase(w.Command[0])
	}
	if w.GoCmd != "" {
		return commandBase(w.GoCmd)
	}
	return ""
}

// commandBase is the last element of a slash path, trailing slashes
// ignored: "./cmd/acme/" -> "acme", "/app/acme" -> "acme".
func commandBase(p string) string {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	return path.Base(p)
}

// RunsAdminListener reports whether w is a workload the render may give an
// admin listener: a forge-built service on a runtime the control plane
// reaches (a cluster through a port-forward, hosted through its executor).
func (w Workload) RunsAdminListener() bool {
	return w.Kind == "service" && w.Built && (w.Runtime == "cluster" || w.Runtime == "hosted")
}

// Serves is the services among those declaring an action that w's process
// serves, sorted; nil when w runs no admin listener or no such process.
func (p Project) Serves(w Workload) []string {
	if !p.Found || !w.RunsAdminListener() || w.Binary() == "" || w.Binary() != p.Binary {
		return nil
	}
	services := p.actionServices()
	var out []string
	for _, proc := range p.Catalog.Processes {
		if !slices.Equal(proc.Command, w.Args) {
			continue
		}
		for _, s := range proc.Serves {
			if services[s.Service] && !slices.Contains(out, s.Service) {
				out = append(out, s.Service)
			}
		}
	}
	slices.Sort(out)
	return out
}

// DArg is the `forge_admin_serves=<quoted json>` binding of the project
// holding workDir (it, or the nearest directory above it with a forge.yaml),
// "" when there is nothing to bind: no project, no action declared, or a
// manifest or catalog that does not read. Unbound, the render gives no
// workload an admin listener; the shape projection reads the same files and
// reports what is wrong with them.
func DArg(workDir string) string {
	root, ok := projectRoot(workDir)
	if !ok {
		return ""
	}
	p, err := Load(root)
	if err != nil || !p.Found {
		return ""
	}
	return BindingDArg(p.Binding())
}

// BindingDArg is b as a `-D` binding: JSON passed as a QUOTED KCL string
// (strconv.Quote), the frontend_outputs and image_digests contract, which
// kcl/render.k json.decodes.
func BindingDArg(b Binding) string {
	raw, err := json.Marshal(b)
	if err != nil {
		return ""
	}
	return DArgName + "=" + strconv.Quote(string(raw))
}

// projectRoot is dir or the nearest directory above it holding forge.yaml.
func projectRoot(dir string) (string, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		if _, err := os.Stat(filepath.Join(abs, "forge.yaml")); err == nil {
			return abs, true
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", false
		}
		abs = parent
	}
}
