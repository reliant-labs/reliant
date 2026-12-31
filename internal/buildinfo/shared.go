package buildinfo

import (
	"fmt"
	"runtime/debug"
	"sort"
	"strings"
)

// SharedIdentity names this forge for a verdict another machine may reuse
// (`forge ci gate --shared-verdicts`): only what pins forge's SOURCE, never
// anything local to this machine (an executable path, its size or mtime).
// Two machines that built forge from the same clean revision, or installed
// the same released version, get the same string.
//
// It returns "" and the reason when no portable name exists: a build from a
// modified working tree (its source is not any revision), a build with no vcs
// revision and no released version, or forge compiled into a host binary from
// a local `replace` (the sibling checkout's revision is not recorded). The
// local verdict cache still works then; only sharing is off.
func SharedIdentity() (string, string) {
	mu.RLock()
	v, c := version, gitCommit
	mu.RUnlock()
	return sharedIdentityFrom(rawBuildInfo(), v, c)
}

// sharedIdentityFrom is the pure decision behind SharedIdentity.
func sharedIdentityFrom(info *debug.BuildInfo, ldflagsVersion, ldflagsCommit string) (string, string) {
	if info == nil {
		return "", "this forge binary carries no build info"
	}
	goVersion := " go=" + info.GoVersion
	if info.Main.Path != forgeModulePath {
		return embeddedSharedIdentity(info, goVersion)
	}
	rev, modified := "", false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if modified {
		return "", "this forge was built from a modified working tree, so no revision names its source"
	}
	if c := strings.TrimSpace(ldflagsCommit); rev == "" && c != "" && c != "unknown" {
		rev = c
	}
	if rev != "" {
		return "forge@" + rev + goVersion, ""
	}
	for _, v := range []string{strings.TrimSpace(ldflagsVersion), info.Main.Version} {
		if exactModuleVersion(v) {
			return "forge " + v + goVersion, ""
		}
	}
	return "", "this forge build records no vcs revision and no released version, so its source cannot be named (build it from a clean checkout with -buildvcs=true)"
}

// embeddedSharedIdentity names forge compiled into a host binary: the forge
// modules' versions, which the module cache holds byte for byte. The host's
// own revision and dirtiness say nothing about forge's bytes.
func embeddedSharedIdentity(info *debug.BuildInfo, goVersion string) (string, string) {
	var parts []string
	for _, dep := range info.Deps {
		if dep == nil || (dep.Path != forgeModulePath && !strings.HasPrefix(dep.Path, forgeModulePath+"/")) {
			continue
		}
		v := dep.Version
		if dep.Replace != nil {
			if !exactModuleVersion(dep.Replace.Version) {
				return "", fmt.Sprintf("forge is compiled into %s from a local replace (%s), whose revision the build does not record", info.Main.Path, dep.Replace.Path)
			}
			v = dep.Replace.Path + "@" + dep.Replace.Version
		}
		if !exactModuleVersion(v[strings.LastIndex(v, "@")+1:]) {
			return "", fmt.Sprintf("forge is compiled into %s at %q (a go.work checkout?), which names no exact source", info.Main.Path, dep.Version)
		}
		parts = append(parts, dep.Path+"@"+v)
	}
	if len(parts) == 0 {
		return "", "the forge module is not in this binary's build info"
	}
	sort.Strings(parts)
	return "forge " + strings.Join(parts, " ") + goVersion, ""
}

// exactModuleVersion reports whether v names exact module bytes: a release
// tag or a pseudo-version, with no "+dirty"-style build metadata.
func exactModuleVersion(v string) bool {
	v = strings.TrimSpace(v)
	return v != "" && v != "(devel)" && v != "dev" && !strings.Contains(v, "+") && strings.HasPrefix(v, "v")
}
