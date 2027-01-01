package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/naming"
)

// CheckServiceNameCollisions refuses two managed services that forge would
// generate into the same handler package. forge names everything it emits
// for a service — internal/handlers/<pkg>/, the composition accessor, the
// frontend hooks file, the MCP tools — from ServiceDef.GenName: the
// service's short name (naming.ServicePackage: "RunService" → "run"), not
// its proto package, unless the service sets (forge.v1.service).codegen_name.
// So reliant.v1.RunService and reliant.engine.v1.RunService both claim
// internal/handlers/run until one of them sets codegen_name. Left to run,
// generate scaffolds one service's rpcs into the other's package and then
// fails in the composition graph with "two nodes named SvcRun", an error
// that names neither proto. This runs right after the descriptor is
// parsed, before any emitter writes, and names both protos and the fix. It
// also refuses a codegen_name that is not a PascalCase identifier.
func CheckServiceNameCollisions(services []ServiceDef) error {
	if err := checkCodegenNames(services); err != nil {
		return err
	}
	byPkg := map[string][]ServiceDef{}
	for _, svc := range services {
		pkg := naming.ServicePackage(svc.GenName())
		byPkg[pkg] = append(byPkg[pkg], svc)
	}
	pkgs := make([]string, 0, len(byPkg))
	for pkg, svcs := range byPkg {
		if len(svcs) > 1 {
			pkgs = append(pkgs, pkg)
		}
	}
	if len(pkgs) == 0 {
		return nil
	}
	sort.Strings(pkgs)
	var b strings.Builder
	for i, pkg := range pkgs {
		if i > 0 {
			b.WriteString("\n")
		}
		svcs := byPkg[pkg]
		sort.Slice(svcs, func(i, j int) bool { return svcs[i].ProtoFile < svcs[j].ProtoFile })
		fmt.Fprintf(&b, "%d services generate into the same handler package internal/handlers/%s/:", len(svcs), pkg)
		for _, svc := range svcs {
			fq := svc.Name
			if svc.Package != "" {
				fq = svc.Package + "." + svc.Name
			}
			if svc.CodegenName != "" {
				fmt.Fprintf(&b, "\n  %s (%s, codegen_name %q)", fq, svc.ProtoFile, svc.CodegenName)
				continue
			}
			fmt.Fprintf(&b, "\n  %s (%s)", fq, svc.ProtoFile)
		}
	}
	cand := renameCandidate(byPkg[pkgs[0]])
	fmt.Fprintf(&b, "\nforge names a service's handler package, composition accessor, frontend hooks and MCP tools by its short name, not its proto package, so each managed service needs a distinct generated name. Give all but one a distinct `codegen_name` (e.g. `option (forge.v1.service) = {codegen_name: %q};` in %s): the wire contract keeps the proto name. Or rename the service (%s → %s), or mark one `// %s` if forge should scaffold nothing for it",
		strings.TrimSuffix(collisionRenameExample(cand), "Service"), cand.ProtoFile, cand.Name, collisionRenameExample(cand), ProtoMarkerUnmanaged)
	return fmt.Errorf("%s", b.String())
}

// checkCodegenNames refuses a (forge.v1.service).codegen_name that is not a
// PascalCase Go identifier: every generated name (a Go package, a field, a
// kebab-case file) is derived from it as from a proto service name, so it
// must have that shape.
func checkCodegenNames(services []ServiceDef) error {
	for _, svc := range services {
		n := svc.CodegenName
		if n == "" || validCodegenName(n) {
			continue
		}
		return fmt.Errorf("%s (%s): codegen_name %q is not a PascalCase identifier: forge derives the handler package, accessor, hooks file and MCP tools from it as from a service name, so write it like one (e.g. %q)",
			svc.Name, svc.ProtoFile, n, strings.TrimSuffix(collisionRenameExample(svc), "Service"))
	}
	return nil
}

func validCodegenName(n string) bool {
	if n == "Service" || n[0] < 'A' || n[0] > 'Z' {
		return false
	}
	for _, r := range n {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// renameCandidate is the colliding service the example renames: the one in
// the most deeply nested proto package (reliant.engine.v1 over reliant.v1),
// usually the newer, more specific one.
func renameCandidate(svcs []ServiceDef) ServiceDef {
	best := svcs[len(svcs)-1]
	for _, svc := range svcs {
		if strings.Count(svc.Package, ".") > strings.Count(best.Package, ".") {
			best = svc
		}
	}
	return best
}

// collisionRenameExample suggests a distinct name for svc by prefixing the
// last non-version segment of its proto package: reliant.engine.v1's
// RunService → EngineRunService.
func collisionRenameExample(svc ServiceDef) string {
	segs := strings.Split(svc.Package, ".")
	for i := len(segs) - 1; i >= 0; i-- {
		s := segs[i]
		if s == "" || isProtoVersionSegment(s) {
			continue
		}
		return naming.ToPascalCase(s) + svc.Name
	}
	return "Other" + svc.Name
}

// isProtoVersionSegment reports whether a proto package segment is a
// version ("v1", "v2beta1").
func isProtoVersionSegment(s string) bool {
	if len(s) < 2 || s[0] != 'v' || s[1] < '0' || s[1] > '9' {
		return false
	}
	return true
}
