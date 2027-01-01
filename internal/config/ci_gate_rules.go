package config

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// validateCIGatePaths rejects a ci.gate.affected_rules entry that could not
// mean anything (no paths, a malformed glob, a rule that selects nothing or
// contradicts itself) and an extra check's malformed `paths`, so a typo is a
// load error at its line rather than a rule that silently never matches.
// Unknown keys are the strict loader's (walkUnknownKeys).
func validateCIGatePaths(cfg *ProjectConfig, root *yaml.Node) []validationIssue {
	var out []validationIssue
	issue := func(segs []string, msg, fix string) {
		line, col := 0, 0
		for n := len(segs); n > 0 && line == 0; n-- {
			line, col = findNodePos(root, segs[:n])
		}
		out = append(out, validationIssue{line: line, column: col, msg: msg, fix: fix})
	}
	globs := func(segs []string, label string, list []string) {
		for j, g := range list {
			if why := badGateGlob(g); why != "" {
				issue(append(append([]string(nil), segs...), fmt.Sprintf("[%d]", j)),
					fmt.Sprintf("%s[%d] %q %s", label, j, g, why),
					"use a project-relative glob: `*.md` (a base name anywhere), `frontends/web/**` (a whole tree), `deploy/kcl/*/main.k` (the whole path).")
			}
		}
	}
	for i, r := range cfg.CI.Gate.AffectedRules {
		at := []string{"ci", "gate", "affected_rules", fmt.Sprintf("[%d]", i)}
		label := fmt.Sprintf("ci.gate.affected_rules[%d]", i)
		key := func(k string) []string { return append(append([]string(nil), at...), k) }
		if r.On != "" && r.On != CIGateOnGoSource {
			issue(key("on"), fmt.Sprintf("%s.on %q is not a known match", label, r.On),
				"the one value is `go-source` (every changed .go file).")
		}
		if len(r.Paths) == 0 && r.On == "" {
			issue(key("paths"), label+" has no paths",
				"set `paths:` to the globs of the changed files the rule claims, e.g. [\"frontends/web/**\"].")
		}
		globs(key("paths"), label+".paths", r.Paths)
		globs(key("except"), label+".except", r.Except)
		for j, p := range r.Packages {
			if strings.TrimSpace(p) == "" || strings.ContainsAny(p, " \t") {
				issue(append(key("packages"), fmt.Sprintf("[%d]", j)),
					fmt.Sprintf("%s.packages[%d] %q is not a Go package pattern", label, j, p),
					"use `./internal/store/...` (a subtree), `./internal/db` (one package) or an import path.")
			}
		}
		for j, p := range r.PackagesImporting {
			if strings.TrimSpace(p) == "" || strings.ContainsAny(p, " \t") || strings.Contains(p, "...") || strings.Contains(p, "{") {
				issue(append(key("packages_importing"), fmt.Sprintf("[%d]", j)),
					fmt.Sprintf("%s.packages_importing[%d] %q is not one package", label, j, p),
					"name the helper package: `./internal/db/testutil` or its import path.")
			}
		}
		for j, p := range r.Packages {
			if t := strings.ReplaceAll(p, "{dir}", ""); strings.ContainsAny(t, "{}") {
				issue(append(key("packages"), fmt.Sprintf("[%d]", j)),
					fmt.Sprintf("%s.packages[%d] %q has an unknown placeholder", label, j, p),
					"the one placeholder is `{dir}`, the matched file's directory below the glob's literal prefix: `./gen/{dir}`.")
			}
		}
		for j, c := range r.FullChecks {
			if strings.TrimSpace(c) == "" {
				issue(append(key("full_checks"), fmt.Sprintf("[%d]", j)),
					fmt.Sprintf("%s.full_checks[%d] is empty", label, j),
					"name a gate row: a path-gated check or test-<frontend>.")
			}
		}
		for j, f := range r.Frontends {
			if strings.TrimSpace(f) == "" {
				issue(append(key("frontends"), fmt.Sprintf("[%d]", j)),
					fmt.Sprintf("%s.frontends[%d] is empty", label, j),
					"name a frontend by its discovered name (the directory under frontends/, e.g. web).")
			}
		}
		if r.Importers && len(r.Packages) == 0 {
			issue(key("importers"), label+" sets importers: true without packages",
				"importers adds the importers of the rule's `packages`: name them (`./gen/{dir}/...`), or drop importers.")
		}
		switch {
		case r.Full && (len(r.Packages) > 0 || len(r.Frontends) > 0 || len(r.PackagesImporting) > 0):
			issue(key("full"), label+" sets full: true and also packages or frontends",
				"a full rule already runs everything: drop full, or drop packages, packages_importing and frontends.")
		case !r.Full && len(r.Packages) == 0 && len(r.Frontends) == 0 && len(r.PackagesImporting) == 0 && len(r.FullChecks) == 0:
			issue(at, label+" selects nothing",
				"give it packages, packages_importing, frontends, full_checks, or full: true with a reason. A file no test reads belongs in ci.gate.affected_ignore.")
		}
	}
	if m := cfg.CI.Gate.AffectedModules; m != "" && m != "auto" {
		issue([]string{"ci", "gate", "affected_modules"}, fmt.Sprintf("ci.gate.affected_modules %q is not a known mode", m),
			"set `affected_modules: auto`, or remove it to keep nested modules on the full suite.")
	}
	if r := cfg.CI.Gate.AffectedReach; r != nil {
		at := []string{"ci", "gate", "affected_reach"}
		switch {
		case r.Mode != "" && r.Mode != "all" && r.Mode != "direct":
			issue(append(at, "mode"), fmt.Sprintf("ci.gate.affected_reach.mode %q is not all or direct", r.Mode),
				"use `mode: direct` (changed packages and their direct importers) or `mode: all` (the default, full transitive reach).")
		case r.TransitiveCap < 0:
			issue(append(at, "transitive_cap"), "ci.gate.affected_reach.transitive_cap is negative",
				"set it to how many transitive importers may join a direct run, e.g. 20; 0 defers them all.")
		case r.TransitiveCap > 0 && r.Mode != "direct":
			issue(append(at, "transitive_cap"), "ci.gate.affected_reach.transitive_cap is set without mode: direct",
				"set `mode: direct`, or drop transitive_cap: full reach has no cap.")
		}
	}
	for i, c := range cfg.CI.Gate.ExtraChecks {
		globs([]string{"ci", "gate", "extra_checks", fmt.Sprintf("[%d]", i), "paths"}, fmt.Sprintf("ci.gate.extra_checks[%d].paths", i), c.Paths)
		for j, p := range c.PathsGoClosure {
			if p = strings.TrimSpace(p); p == "" || strings.HasPrefix(p, "-") || strings.ContainsAny(p, "*?[") {
				issue([]string{"ci", "gate", "extra_checks", fmt.Sprintf("[%d]", i), "paths_go_closure", fmt.Sprintf("[%d]", j)},
					fmt.Sprintf("ci.gate.extra_checks[%d].paths_go_closure[%d] %q is not a Go package pattern", i, j, c.PathsGoClosure[j]),
					"name packages as go list does: \"./tools/docgen\", \"./tools/docgen/...\" or an import path.")
			}
		}
	}
	return out
}

// badGateGlob says why g cannot be a project-relative gate glob, or "".
func badGateGlob(g string) string {
	s := filepath.ToSlash(strings.TrimSpace(g))
	switch {
	case s == "":
		return "is empty"
	case strings.HasPrefix(s, "/") || filepath.IsAbs(g):
		return "is absolute; changed files are project-relative"
	case s == ".." || strings.HasPrefix(s, "../") || strings.Contains(s, "/../"):
		return "leaves the project"
	}
	if _, err := path.Match(strings.TrimSuffix(strings.TrimPrefix(s, "./"), "/**"), ""); err != nil {
		return "is not a valid glob (" + err.Error() + ")"
	}
	return ""
}
