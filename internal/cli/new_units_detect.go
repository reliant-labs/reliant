package cli

import (
	"fmt"

	"github.com/reliant-labs/forge/internal/stackdetect"
)

// The build units of a repo in any language, for `project new --in-place
// --kind any` (one workload each) and `--kind observe` (one entry each in
// the env document's record-only `workloads:`).
//
// stackdetect (internal/stackdetect) does the detecting, and `forge project
// detect` prints it; this file adapts a detected unit to a record-only
// workload: its name, kind, Dockerfile and port, and the deploy-tool examples
// --kind any writes beside it. What those bind is unchanged by the framework
// a unit turns out to be: every unit is record-only until its binding gets
// hooks.

// buildUnit is one deployable or shippable thing in the repo.
type buildUnit struct {
	// Name is its workload name (a DNS label): the project's for the root,
	// the directory's otherwise.
	Name string
	// Dir is where it lives, relative to the root ("" = the root).
	Dir string
	// Marker is the file that identified it (relative to the root), and
	// What a short description of what that file says it is.
	Marker string
	What   string
	// Dockerfile is the Dockerfile it builds from (relative to the root),
	// "" when it has none: forge then builds nothing for it.
	Dockerfile string
	// Kind is the workload kind: service; worker for a Dockerfile'd unit
	// that listens on nothing and is named like one; tool for an app a
	// store ships.
	Kind string
	// Port is the port its Dockerfile EXPOSEs (0: none).
	Port int
	// Hooks are commented OnExternal hook examples for its deploy tool;
	// Build an example of how the team builds it outside forge.
	Hooks []string
	Build string
	// Preset is a forge.platforms preset that drives its deploy tool, as a
	// commented KCL binding ("" when forge has none).
	Preset string
	// Detected is the unit as stackdetect read it: its framework, suggested
	// build and runtime.
	Detected stackdetect.Unit
}

// detectUnits lists root's build units (the root first, then each top-level
// directory in name order) and what it passed over, with why.
func detectUnits(root, project string) (units []buildUnit, skipped []string) {
	found, skipped := stackdetect.Detect(root)
	for _, d := range found {
		units = append(units, adaptUnit(d, project))
	}
	dedupeUnitNames(units)
	return units, skipped
}

// adaptUnit is a detected unit as a record-only workload.
func adaptUnit(d stackdetect.Unit, project string) buildUnit {
	u := buildUnit{
		Dir: d.Dir, Marker: d.Marker, What: d.What, Kind: "service", Detected: d,
		Hooks: d.External.Hooks, Build: d.External.Build, Preset: d.External.Preset,
	}
	if d.Dir == "." {
		u.Dir = ""
		u.Name = workloadName(project)
	} else {
		u.Name = workloadName(d.Dir)
	}
	if d.Build.Kind == stackdetect.BuildDocker {
		u.Dockerfile = d.Build.Dockerfile
		if d.Runtime.PortSource == stackdetect.PortDockerfileExpose {
			u.Port = d.Runtime.Port
		}
	}
	switch d.Runtime.Kind {
	case stackdetect.RuntimeWorker, stackdetect.RuntimeTool:
		u.Kind = d.Runtime.Kind
	}
	return u
}

// unitMarkerNames lists what detectUnits recognizes, for the refusal that
// found none.
func unitMarkerNames() string { return stackdetect.MarkerNames() }

// dedupeUnitNames makes names and their KCL identifiers unique, appending
// -2, -3, … without taking another unit's original name or identifier.
func dedupeUnitNames(units []buildUnit) {
	reservedNames, reservedIdents := map[string]bool{}, map[string]bool{}
	for _, u := range units {
		reservedNames[u.Name] = true
		reservedIdents[workloadIdent(u.Name)] = true
	}
	usedNames, usedIdents := map[string]bool{}, map[string]bool{}
	for i := range units {
		base := units[i].Name
		name := base
		if usedNames[name] || usedIdents[workloadIdent(name)] {
			for suffix := 2; ; suffix++ {
				name = fmt.Sprintf("%s-%d", base, suffix)
				if !reservedNames[name] && !reservedIdents[workloadIdent(name)] {
					break
				}
			}
		}
		units[i].Name = name
		usedNames[name], usedIdents[workloadIdent(name)] = true, true
		reservedNames[name], reservedIdents[workloadIdent(name)] = true, true
	}
}

// unitSummary is the one-line description of u the detection summary prints:
// what it is, and the build and runtime forge suggests for it.
func unitSummary(u buildUnit) string {
	where := "the root"
	if u.Dir != "" {
		where = u.Dir + "/"
	}
	s := fmt.Sprintf("%s (%s, at %s): %s, from %s", u.Name, u.Kind, where, u.What, u.Marker)
	if u.Port > 0 {
		s += fmt.Sprintf(", port %d", u.Port)
	}
	return s + "; " + u.Detected.Summary()
}
