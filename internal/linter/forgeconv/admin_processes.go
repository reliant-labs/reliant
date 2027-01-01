// File: internal/linter/forgeconv/admin_processes.go
//
// forgeconv-admin-processes: which process serves each admin action, in a
// project that says so by hand (forge skill load api-admin).
//
// The admin-action join (internal/adminserve) names, for each service
// declaring an action, the processes that serve it: the `//forge:root`s of
// gen/forge_service_catalog.json, else the processes a hand-composed project
// declares in forge.processes.yaml. The rule judges the declaration, where a
// mistake otherwise surfaces only at `forge env deploy`, as an action served
// by no workload:
//
//   - a declaration that does not decode;
//   - a declaration beside a generated catalog, which is ignored (the roots
//     win: they are derived from the code that runs);
//   - a declared service no proto in the project defines;
//   - a service declaring an action that no declared process serves;
//   - actions in a project with neither a catalog nor a declaration.
//
// A generated catalog is not judged for coverage: it records the route sets
// forge generates, not services a root mounts by hand, so a service missing
// from it is not proof that nothing serves it.

package forgeconv

import (
	"fmt"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/adminserve"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/pkg/servicecatalog"
)

const ruleAdminProcesses = "forgeconv-admin-processes"

// adminProcesses is forgeconv-admin-processes over projectDir, whose
// descriptor records services; findings keyed by the file they concern
// (forge.processes.yaml, or "" for the project).
func adminProcesses(projectDir string, services []codegen.ServiceDef) map[string][]Finding {
	known := map[string]bool{}
	var actions []string
	for _, svc := range services {
		fq := svc.Name
		if svc.Package != "" {
			fq = svc.Package + "." + svc.Name
		}
		known[fq] = true
		for _, m := range svc.Methods {
			if m.Admin != nil {
				actions = append(actions, fq)
				break
			}
		}
	}
	sort.Strings(actions)

	out := map[string][]Finding{}
	file := adminserve.DeclaredPath
	report := func(key string, line int, msg, fix string) {
		f := Finding{Rule: ruleAdminProcesses, Severity: SeverityError, File: key, Line: line, Message: msg, Remediation: fix + adminSkill}
		out[key] = append(out[key], f)
	}

	catalog, declared, err := adminserve.ReadDeclared(projectDir)
	derived := adminserve.HasDerivedCatalog(projectDir)
	switch {
	case declared && derived:
		report(file, 1,
			fmt.Sprintf("%s is ignored: this project's processes are its //forge:root structs, and `forge generate` derives the services each serves into %s", file, servicecatalog.GeneratedPath),
			"delete "+file+"; a root serves an admin action's service by mounting its route set")
		return out
	case declared && err != nil:
		report(file, 0, fmt.Sprintf("%v, so no workload can be found to serve an admin action", err),
			"fix the declaration: processes: [{command: [<args>], services: [<pkg>.<Service>, …]}]")
		return out
	case !declared && !derived:
		if len(actions) > 0 {
			report("", 0,
				fmt.Sprintf("services %s declare admin actions, but nothing says which process serves them: the project has no //forge:root (so no %s) and no %s", strings.Join(actions, ", "), servicecatalog.GeneratedPath, file),
				"run `forge generate` if the project has //forge:root structs; if it composes its servers by hand, declare each process's command path and services in "+file)
		}
		return out
	case !declared:
		return out
	}

	served := map[string]bool{}
	for _, p := range catalog.Processes {
		for _, s := range p.Serves {
			served[s.Service] = true
			if !known[s.Service] {
				report(file, p.Source.Line,
					fmt.Sprintf("process %q declares service %s, which no proto in this project defines", strings.Join(p.Command, " "), s.Service),
					"name the service as its proto declares it (package.Service), or remove it")
			}
		}
	}
	for _, svc := range actions {
		if !served[svc] {
			report(file, 0,
				fmt.Sprintf("service %s declares admin actions, but no process in %s serves it, so no workload can run them", svc, file),
				"add the service to the services of the process that mounts it (by its command path)")
		}
	}
	return out
}
