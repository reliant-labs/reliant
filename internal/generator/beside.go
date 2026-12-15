package generator

import (
	"fmt"
	"strings"
)

// `forge project new --kind service --beside <dir>` — the strangler path: a
// new forge-native Go project beside a legacy app it has not replaced yet.
// The legacy app is read as --kind app reads it (internal/cli's detectApp,
// its paths already made relative to the Go project's root), and declared
// in the Go project's own deploy/kcl: its workloads in workloads.k, and one
// binding line each in every env's `_workloads` list (hosted on Reliant
// Cloud beside `_api` in a deployed env; on the host, or through its compose
// file, in dev). This file renders those declarations and lines; the CLI
// appends them to the files the service scaffold wrote.

// BesideDecl is one legacy declaration for workloads.k.
type BesideDecl struct {
	// Name is the workload's name; Ident its KCL identifier.
	Name   string
	Ident  string
	Stanza string
}

// BesideMigrateName is the legacy migration job's name: the Go project's own
// job is `migrate`.
func BesideMigrateName(spec AppSpec) string {
	return spec.workload(spec.Migrate.Workload).Name + "-migrate"
}

func besideMigrateIdent(spec AppSpec) string {
	return spec.workload(spec.Migrate.Workload).Ident + "_migrate"
}

// BesideDeclarations are the legacy app's workloads (and its migration job)
// as workloads.k declarations. The Go project's workloads.k imports forge
// and forge.workloads as fw, not forge.tiers.
func BesideDeclarations(spec AppSpec) []BesideDecl {
	var out []BesideDecl
	for _, w := range spec.Workloads {
		out = append(out, BesideDecl{Name: w.Name, Ident: w.Ident, Stanza: appWorkloadStanza(spec, w, "fw.Probes")})
	}
	if spec.Migrate != nil {
		out = append(out, BesideDecl{Name: BesideMigrateName(spec), Ident: besideMigrateIdent(spec),
			Stanza: appMigrateStanza(spec, BesideMigrateName(spec), besideMigrateIdent(spec))})
	}
	return out
}

// BesideEnv is what an env's main.k already declares that a legacy binding
// may use.
type BesideEnv struct {
	// Dev is the local loop (host processes, compose), not a deployed env.
	Dev bool
	// Database is the expression of the env's database URL: `_database_url`
	// in dev, `forge.DatabaseRef {name = _db.name}` in a deployed env; ""
	// when the env declares no database.
	Database string
}

// BesideBindings are the lines binding the legacy app in one env's
// `_workloads` list, and the notes (what it could not bind, and why) the
// CLI prints.
func BesideBindings(spec AppSpec, env BesideEnv) (lines, notes []string) {
	if env.Dev {
		return besideDevBindings(spec, env)
	}
	if m := spec.Migrate; m != nil {
		owner := spec.workload(m.Workload)
		if env.Database == "" {
			notes = append(notes, fmt.Sprintf("%s is not bound: the env declares no database for it to migrate", BesideMigrateName(spec)))
		} else {
			adds := []string{}
			for _, n := range owner.databaseEnv() {
				adds = append(adds, "env."+n+" = "+env.Database)
			}
			for _, s := range owner.Secrets {
				adds = append(adds, fmt.Sprintf("env.%s = forge.ManagedSecret {name = %s}", s, kclStr(s)))
			}
			lines = append(lines, fmt.Sprintf("    wl.%s | {runtime = forge.OnHosted {}} | {%s}", besideMigrateIdent(spec), strings.Join(adds, ", ")))
		}
	}
	for _, w := range spec.Workloads {
		var adds []string
		if w.UsesDatabase {
			if env.Database == "" {
				notes = append(notes, fmt.Sprintf("%s reads DATABASE_URL, and the env declares no database: deliver it (forge secret set)", w.Name))
			} else {
				for _, n := range w.databaseEnv() {
					adds = append(adds, "env."+n+" = "+env.Database)
				}
			}
		}
		for _, s := range w.Secrets {
			adds = append(adds, fmt.Sprintf("env.%s = forge.ManagedSecret {name = %s}", s, kclStr(s)))
		}
		line := fmt.Sprintf("    wl.%s | {runtime = forge.OnHosted {}}", w.Ident)
		if len(adds) > 0 {
			line += " | {" + strings.Join(adds, ", ") + "}"
		}
		lines = append(lines, line)
	}
	return lines, notes
}

// besideDevBindings binds the legacy app in dev: its own compose file when
// it has one (every service, as `docker compose up` ran it), else each
// workload as a host process running its dev command.
func besideDevBindings(spec AppSpec, env BesideEnv) (lines, notes []string) {
	if spec.ComposeFile != "" {
		for _, d := range spec.DevOnly {
			lines = append(lines, fmt.Sprintf("    fw.Workload {name = %s, runtime = forge.OnCompose {file = %s, service = %s}}  # %s",
				kclStr(d.Name), kclStr(spec.ComposeFile), kclStr(d.ComposeService), d.Why))
		}
		for _, w := range spec.Workloads {
			lines = append(lines, fmt.Sprintf("    fw.Workload {name = %s, runtime = forge.OnCompose {file = %s, service = %s}}",
				kclStr(w.Name), kclStr(spec.ComposeFile), kclStr(w.ComposeService)))
		}
		return lines, notes
	}
	if spec.Migrate != nil {
		notes = append(notes, fmt.Sprintf("%s is not bound in dev: run the legacy app's migrations yourself (%s)",
			BesideMigrateName(spec), strings.Join(spec.Migrate.Command, " ")))
	}
	for _, w := range spec.Workloads {
		env2 := "wl." + w.Ident + ".env"
		runtime := fmt.Sprintf("forge.OnHost {working_dir = %s}", kclStr(emptyAsDot(w.DevDir)))
		if w.Port > 0 {
			port := fmt.Sprintf("plugin.resolve_port(%s, %d)", kclStr(spec.ProjectName+"-dev-"+w.Name), w.Port)
			env2 += " | {PORT = str(" + port + ")}"
			runtime = fmt.Sprintf("forge.OnHost {listen_ports = [%s], working_dir = %s}", port, kclStr(emptyAsDot(w.DevDir)))
		}
		if w.UsesDatabase {
			if env.Database == "" {
				notes = append(notes, fmt.Sprintf("%s reads DATABASE_URL, and dev declares no database: set it in deploy/kcl/dev/main.k", w.Name))
			} else {
				for _, n := range w.databaseEnv() {
					env2 += " | {" + n + " = " + env.Database + "}"
				}
			}
		}
		if len(w.Secrets) > 0 {
			notes = append(notes, fmt.Sprintf("%s reads %s: dev does not deliver them; add them to its line in deploy/kcl/dev/main.k", w.Name, strings.Join(w.Secrets, ", ")))
		}
		lines = append(lines, fmt.Sprintf("    wl.%s | {command = %s, env = %s, runtime = %s}  # check: %s",
			w.Ident, kclList(w.DevCommand), env2, runtime, w.DevCommandSource))
	}
	return lines, notes
}
