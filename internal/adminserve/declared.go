package adminserve

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/pkg/servicecatalog"
)

// DeclaredPath is where a project forge cannot derive processes for declares
// them, relative to the project root: one that composes its servers by hand,
// with no `//forge:root` and so no gen/forge_service_catalog.json. Each entry
// is a process of the module's binary, by the command path that runs it (a
// workload's args), and the proto services it serves:
//
//	processes:
//	  - command: [admin-api]
//	    services:
//	      - billing.v1.BillingAdminService
//	      - users.v1.UserAdminService
//
// It is read only when the generated catalog is absent: a project with roots
// has its processes derived from code, and a declaration beside them is
// ignored (forgeconv-admin-processes reports it).
//
// It sits beside forge.yaml, never in a `forge/` directory: KCL resolves
// `import forge` to a `forge/` directory beside a project-root kcl.mod
// before the vendored module, so one would break every env's render; and
// `.forge/` is per-developer state its scaffolded .gitignore ignores.
const DeclaredPath = "forge.processes.yaml"

// DeclaredResolution is the Serve.Resolution of a service a DeclaredPath
// process declares: stated by the project, not derived from a route set.
const DeclaredResolution = "declared_process"

// declaredFile is DeclaredPath's document.
type declaredFile struct {
	Processes []declaredProcess `yaml:"processes"`
}

// declaredProcess is one entry of declaredFile.
type declaredProcess struct {
	Command  []string `yaml:"command"`
	Services []string `yaml:"services"`
}

// DecodeDeclared decodes raw, a DeclaredPath document, into the catalog the
// admin-action join reads: one Process per entry, with its command and a
// Serve per service, located at the entry's line in DeclaredPath. It refuses
// an unknown key, no process, an entry with no command or no service, an
// empty command word, a service that is not a fully-qualified proto name
// (`pkg.v1.Service`), a service listed twice in one entry and two entries
// with one command path.
func DecodeDeclared(raw []byte) (servicecatalog.Catalog, error) {
	var doc declaredFile
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return servicecatalog.Catalog{}, err
	}
	if len(doc.Processes) == 0 {
		return servicecatalog.Catalog{}, errors.New("declares no process: list each under processes:, with its command and the services it serves")
	}
	lines := declaredLines(raw)
	c := servicecatalog.Catalog{Schema: servicecatalog.Schema, Processes: []servicecatalog.Process{}, Services: []servicecatalog.Service{},
		Components: []servicecatalog.Component{}, Bindings: []servicecatalog.Binding{}, Clients: []servicecatalog.Client{}, Diagnostics: []servicecatalog.Diagnostic{}}
	seen := map[string]int{}
	for i, p := range doc.Processes {
		at := fmt.Sprintf("processes[%d]", i)
		if len(p.Command) == 0 {
			return servicecatalog.Catalog{}, fmt.Errorf("%s has no command: name the command path a workload runs it by (its args), e.g. command: [api]", at)
		}
		if slices.ContainsFunc(p.Command, func(w string) bool { return strings.TrimSpace(w) == "" }) {
			return servicecatalog.Catalog{}, fmt.Errorf("%s: command %q has an empty word", at, p.Command)
		}
		key := strings.Join(p.Command, " ")
		if j, dup := seen[key]; dup {
			return servicecatalog.Catalog{}, fmt.Errorf("%s: command %q is processes[%d]'s too: list each process once, with every service it serves", at, p.Command, j)
		}
		seen[key] = i
		if len(p.Services) == 0 {
			return servicecatalog.Catalog{}, fmt.Errorf("%s (command %q) serves no service: list the proto services it serves, fully qualified", at, p.Command)
		}
		proc := servicecatalog.Process{ID: DeclaredPath + "#" + key, Command: append([]string{}, p.Command...),
			Components: []string{}, Serves: []servicecatalog.Serve{}, Clients: []string{}}
		if i < len(lines) {
			proc.Source = servicecatalog.Source{Path: DeclaredPath, Line: lines[i]}
		}
		for _, s := range p.Services {
			if !protoServiceName(s) {
				return servicecatalog.Catalog{}, fmt.Errorf("%s: service %q is not a fully-qualified proto service name (package.Service, e.g. billing.v1.BillingAdminService)", at, s)
			}
			if slices.ContainsFunc(proc.Serves, func(v servicecatalog.Serve) bool { return v.Service == s }) {
				return servicecatalog.Catalog{}, fmt.Errorf("%s: service %s is listed twice", at, s)
			}
			proc.Serves = append(proc.Serves, servicecatalog.Serve{Service: s, Resolution: DeclaredResolution})
		}
		c.Processes = append(c.Processes, proc)
	}
	return c, nil
}

// ReadDeclared reads projectDir's DeclaredPath: found is false when the
// project has none. A file that does not decode is an error naming it.
func ReadDeclared(projectDir string) (c servicecatalog.Catalog, found bool, err error) {
	raw, err := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(DeclaredPath)))
	if errors.Is(err, fs.ErrNotExist) {
		return servicecatalog.Catalog{}, false, nil
	}
	if err != nil {
		return servicecatalog.Catalog{}, true, err
	}
	if c, err = DecodeDeclared(raw); err != nil {
		return servicecatalog.Catalog{}, true, fmt.Errorf("%s: %w", DeclaredPath, err)
	}
	return c, true, nil
}

// HasDerivedCatalog reports whether `forge generate` wrote projectDir a
// service catalog (gen/forge_service_catalog.json): its processes are
// `//forge:root`s, derived from code, and DeclaredPath is not read.
func HasDerivedCatalog(projectDir string) bool {
	_, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(servicecatalog.GeneratedPath)))
	return err == nil
}

// declaredLines is the line of each entry of raw's processes list, in
// order; nil when raw has no such list (DecodeDeclared has refused it).
func declaredLines(raw []byte) []int {
	var root yaml.Node
	if yaml.Unmarshal(raw, &root) != nil || len(root.Content) == 0 {
		return nil
	}
	m := root.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != "processes" {
			continue
		}
		var out []int
		for _, e := range m.Content[i+1].Content {
			out = append(out, e.Line)
		}
		return out
	}
	return nil
}

// protoServiceName reports whether s is a fully-qualified proto name: at
// least a package and a name, each part an ASCII identifier.
func protoServiceName(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for i, r := range p {
			if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
				return false
			}
		}
	}
	return true
}
