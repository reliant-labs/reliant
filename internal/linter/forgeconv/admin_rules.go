// File: internal/linter/forgeconv/admin_rules.go
//
// The admin actions lane: six rules over the rpcs that declare
// `(forge.v1.method).admin`, an operation an operator runs against a
// deployed env (forge skill load api-admin).
//
//   - forgeconv-admin-described: the rpc's leading comment is the action's
//     help and each request field's comment its form help, so an action
//     needs both.
//   - forgeconv-admin-roles: an action names at least one role, each
//     lower_snake (the form KCL's AdminActions.roles keys take).
//   - forgeconv-admin-shape: admin on a streaming rpc (`forge generate`
//     refuses it too); from_row without a subject; hidden on a field that
//     is neither prefilled (from_row) nor optional; an optional reason on a
//     mutating rpc; a dangerous action that is bulk-runnable; a bulk bound
//     outside 0..1000.
//   - forgeconv-admin-subject: the subject names no table the migrations
//     create, or a from_row names no column of it.
//   - forgeconv-admin-row-subject: a (forge.v1.admin_field).row_subject
//     names a subject no action declares (so its rows offer nothing), sits
//     on a response field that is not a repeated message (so there are no
//     rows), or on a request field (where it means nothing).
//   - forgeconv-admin-processes: which process serves each action, as a
//     hand-composed project declares it (admin_processes.go).
//
// ── Source of truth ──────────────────────────────────────────────────────
//
// gen/forge_descriptor/, whose methods carry Admin and whose schemas carry
// each field's (forge.v1.admin_field), as `forge generate` recorded them
// from the COMPILED descriptors: the inputs codegen.AdminActions decides the
// manifest from. The raw proto scan places each finding on its rpc's line
// and reads the request fields' comments (uncommentedRequestFields, shared
// with the MCP lane). The subject rule reads the tables the project's
// migrations create (database.ParseMigrationsForSchema), and says nothing
// when the project has no migrations to read.
//
// A descriptor that records no admin declaration while the source declares
// one predates the option and yields one finding asking for `forge
// generate`. Each rule is warn-first through the rollout table.

package forgeconv

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/database"
	"github.com/reliant-labs/forge/pkg/adminaction"
)

// The stable rule IDs.
const (
	ruleAdminDescribed = "forgeconv-admin-described"
	ruleAdminRoles     = "forgeconv-admin-roles"
	ruleAdminShape     = "forgeconv-admin-shape"
	ruleAdminSubject   = "forgeconv-admin-subject"
	// ruleAdminRowSubject judges (forge.v1.admin_field).row_subject.
	ruleAdminRowSubject = "forgeconv-admin-row-subject"
)

const adminSkill = " (forge skill load api-admin)"

// reAdminOption finds an admin declaration in proto source.
var reAdminOption = regexp.MustCompile(`\badmin\s*:`)

// reAdminRole is the shape of a role name.
var reAdminRole = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// checkAdmin runs the four admin rules over the tree rooted at rootDir (the
// project's proto/ directory) and returns findings keyed by each file's
// path relative to rootDir.
func checkAdmin(rootDir string, protoFiles []string) map[string][]Finding {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil
	}
	projectDir := filepath.Dir(absRoot)
	services, err := codegen.ParseDeclaredServices(projectDir)
	if err != nil || len(services) == 0 {
		// forgeconv-activity-declared already reports an unreadable
		// descriptor; no descriptor means nothing generated yet.
		return nil
	}

	lines := map[string]int{}
	sources := map[string]string{} // rel file → content
	declared := false
	for _, f := range protoFiles {
		content, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absRoot, absPath(f))
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		sources[rel] = string(content)
		if reAdminOption.MatchString(stripLineComments(string(content))) {
			declared = true
		}
		for _, svc := range parseProtoFile(f, string(content)).Services {
			for _, m := range svc.Methods {
				lines[rel+"|"+svc.Name+"|"+m.Name] = m.Line
			}
		}
	}

	l := &adminLint{absRoot: absRoot, projectDir: projectDir, sources: sources, out: map[string][]Finding{},
		subjects: map[string]bool{}, rowSeen: map[string]bool{}}
	for _, svc := range services {
		for _, m := range svc.Methods {
			if m.Admin != nil && m.Admin.Subject != "" && !m.ClientStreaming && !m.ServerStreaming {
				l.subjects[m.Admin.Subject] = true
			}
		}
	}
	recorded := false
	for _, svc := range services {
		file := filepath.ToSlash(svc.ProtoFile)
		for _, m := range svc.Methods {
			if m.Admin == nil {
				continue
			}
			recorded = true
			l.judge(svc, m, file, lines[file+"|"+svc.Name+"|"+m.Name])
		}
	}

	if declared && !recorded {
		l.out[""] = append(l.out[""], Finding{
			Rule:        ruleAdminShape,
			Severity:    SeverityError,
			Message:     "gen/forge_descriptor/ predates admin action declarations, so they cannot be checked",
			Remediation: "run `forge generate`",
		})
	}
	for key, fs := range adminProcesses(projectDir, services) {
		l.out[key] = append(l.out[key], fs...)
	}
	return l.out
}

// adminLint is one run of the admin rules: the sources the raw scan read,
// the tables the migrations create (read on first need), and the findings.
type adminLint struct {
	absRoot, projectDir string
	sources             map[string]string
	tables              map[string]map[string]bool
	tablesRead          bool
	// subjects are the subjects the project's actions declare; rowSeen the
	// row_subject fields already judged ("<message>.<field>"), so a message
	// two actions return is reported once.
	subjects map[string]bool
	rowSeen  map[string]bool
	out      map[string][]Finding
}

// adminAt reports one finding of an action, on its rpc's line.
type adminAt func(rule, msg, fix string)

// judge runs every rule over one rpc declaring admin, in proto file file
// (slash-separated) on line.
func (l *adminLint) judge(svc codegen.ServiceDef, m codegen.Method, file string, line int) {
	at := func(rule, msg, fix string) {
		key := filepath.FromSlash(file)
		l.out[key] = append(l.out[key], Finding{Rule: rule, Severity: SeverityError, File: key, Line: line, Message: msg, Remediation: fix + adminSkill})
	}
	rpc := svc.Name + "." + m.Name

	// forgeconv-admin-shape: streaming. Nothing else is judged: `forge
	// generate` refuses the action outright.
	if m.ClientStreaming || m.ServerStreaming {
		at(ruleAdminShape,
			fmt.Sprintf("rpc %s is streaming and declares (forge.v1.method).admin; an admin action is one request and one response, so `forge generate` refuses it", rpc),
			"remove admin from it, or offer a unary rpc as the action")
		return
	}
	fields := svc.Schemas[adminInputFQ(svc, m)]
	l.described(at, rpc, m)
	adminRoles(at, rpc, m.Admin.Roles)
	adminShape(at, rpc, m, fields)
	l.subject(at, rpc, m.Admin.Subject, fields)
	l.rowSubjects(at, rpc, svc, m, fields)
}

// rowSubjects is forgeconv-admin-row-subject over one action: row_subject
// on its request fields, and on the fields of its response and of every
// message the response reaches.
func (l *adminLint) rowSubjects(at adminAt, rpc string, svc codegen.ServiceDef, m codegen.Method, request []codegen.SchemaFieldDef) {
	for _, f := range request {
		if f.Admin != nil && f.Admin.RowSubject != "" {
			at(ruleAdminRowSubject,
				fmt.Sprintf("admin action %s: request field %s declares row_subject %q, which only a repeated message field of a response can carry", rpc, f.Name, f.Admin.RowSubject),
				"remove row_subject from the request field")
		}
	}
	out := m.OutputTypeFQ
	if out != "" {
		out = strings.TrimPrefix(out, ".")
	} else {
		out = svc.Package + "." + m.OutputType
	}
	visited := map[string]bool{}
	var walk func(msg string)
	walk = func(msg string) {
		if visited[msg] {
			return
		}
		visited[msg] = true
		var nested []string
		for _, f := range svc.Schemas[msg] {
			if f.Kind == "message" && f.TypeName != "" {
				nested = append(nested, strings.TrimPrefix(f.TypeName, "."))
			}
			if f.Kind == "map" && f.MapValueKind == "message" && f.MapValueTypeName != "" {
				nested = append(nested, strings.TrimPrefix(f.MapValueTypeName, "."))
			}
			if f.Admin == nil || f.Admin.RowSubject == "" || l.rowSeen[msg+"."+f.Name] {
				continue
			}
			l.rowSeen[msg+"."+f.Name] = true
			subject := f.Admin.RowSubject
			switch {
			case !f.Repeated || f.Kind != "message":
				at(ruleAdminRowSubject,
					fmt.Sprintf("admin action %s: response field %s.%s declares row_subject %q but is not a repeated message, so it has no rows to offer actions on", rpc, msg, f.Name, subject),
					"put row_subject on a repeated message field (each item a row), or remove it")
			case !l.subjects[subject]:
				at(ruleAdminRowSubject,
					fmt.Sprintf("admin action %s: response field %s.%s declares row_subject %q, but no admin action declares subject %q, so its rows offer no action", rpc, msg, f.Name, subject, subject),
					fmt.Sprintf("declare subject: %q on the actions its rows should offer, or name the subject those actions declare", subject))
			}
		}
		for _, n := range nested {
			walk(n)
		}
	}
	walk(out)
}

// described is forgeconv-admin-described: the rpc's comment and each
// request field's.
func (l *adminLint) described(at adminAt, rpc string, m codegen.Method) {
	if strings.TrimSpace(m.Description) == "" {
		at(ruleAdminDescribed,
			fmt.Sprintf("rpc %s is an admin action and has no leading comment; the comment is the help an operator reads before running it", rpc),
			"write the rpc's leading comment: what the action does, what it changes, and when an operator should run it")
	}
	missing, err := uncommentedRequestFields(l.absRoot, l.sources, m)
	switch {
	case err != nil:
		at(ruleAdminDescribed,
			fmt.Sprintf("rpc %s is an admin action, but its request documentation cannot be checked: %v", rpc, err),
			"make the request proto source available and run `forge generate`")
	case len(missing) > 0:
		at(ruleAdminDescribed,
			fmt.Sprintf("rpc %s is an admin action, but its request fields %s have no comment, so the operator's form shows only their names", rpc, strings.Join(missing, ", ")),
			"comment each field of "+shortName(m)+": what it holds, its format and its default")
	}
}

// adminRoles is forgeconv-admin-roles.
func adminRoles(at adminAt, rpc string, roles []string) {
	var bad []string
	for _, r := range roles {
		if !reAdminRole.MatchString(r) {
			bad = append(bad, fmt.Sprintf("%q", r))
		}
	}
	switch {
	case len(roles) == 0:
		at(ruleAdminRoles,
			fmt.Sprintf("rpc %s is an admin action that names no role, so only the org's owners can run it", rpc),
			`name the operator roles that may run it: admin: {roles: ["support"]}; each env declares who holds a role`)
	case len(bad) > 0:
		at(ruleAdminRoles,
			fmt.Sprintf("rpc %s names roles %s that are not lower_snake ([a-z][a-z0-9_]*), so no env's AdminActions.roles can declare who holds them", rpc, strings.Join(bad, ", ")),
			`spell each role in lower_snake ("support", "billing_admin")`)
	}
}

// adminShape is forgeconv-admin-shape over a unary action: the
// declaration's own consistency.
func adminShape(at adminAt, rpc string, m codegen.Method, fields []codegen.SchemaFieldDef) {
	a := m.Admin
	var shape []string
	for _, f := range fields {
		fa := f.Admin
		if fa == nil {
			continue
		}
		if fa.FromRow != "" && a.Subject == "" {
			shape = append(shape, fmt.Sprintf("request field %s takes from_row %q but the action declares no subject, so there is no row to take it from", f.Name, fa.FromRow))
		}
		if fa.Hidden && fa.FromRow == "" && !canBeUnset(f) {
			shape = append(shape, fmt.Sprintf("request field %s is hidden but neither prefilled from a row (from_row) nor optional, so the operator can never set it", f.Name))
		}
	}
	if a.Reason == adminaction.ReasonOptional && m.Activity != nil && m.Activity.Mutating {
		shape = append(shape, "it makes the reason optional, but the rpc mutates (it is not read-named and does not declare idempotency_level = NO_SIDE_EFFECTS); a change to a deployed env records why")
	}
	if a.Dangerous && a.BulkMaxRows > 0 {
		shape = append(shape, fmt.Sprintf("it is dangerous and bulk-runnable (bulk_max_rows: %d); a dangerous action never runs in bulk", a.BulkMaxRows))
	}
	if a.BulkMaxRows < 0 || a.BulkMaxRows > adminaction.MaxBulkRows {
		shape = append(shape, fmt.Sprintf("bulk_max_rows %d is outside 0..%d, so `forge generate` refuses it", a.BulkMaxRows, adminaction.MaxBulkRows))
	}
	for _, s := range shape {
		at(ruleAdminShape, fmt.Sprintf("admin action %s: %s", rpc, s),
			"fix the (forge.v1.method).admin / (forge.v1.admin_field) declaration")
	}
}

// subject is forgeconv-admin-subject: the subject table and the from_row
// columns, against the tables the migrations create. Silent when the action
// names no subject or the project has no migrations to read.
func (l *adminLint) subject(at adminAt, rpc, subject string, fields []codegen.SchemaFieldDef) {
	if subject == "" {
		return
	}
	if !l.tablesRead {
		l.tables, l.tablesRead = migrationTables(l.projectDir), true
	}
	if l.tables == nil {
		return
	}
	cols, ok := l.tables[subject]
	if !ok {
		at(ruleAdminSubject,
			fmt.Sprintf("admin action %s names subject %q, but no migration creates that table, so no data-browser row offers it", rpc, subject),
			"set subject to the table the action works on, as db/migrations names it")
		return
	}
	for _, f := range fields {
		if f.Admin != nil && f.Admin.FromRow != "" && !cols[f.Admin.FromRow] {
			at(ruleAdminSubject,
				fmt.Sprintf("admin action %s: request field %s takes from_row %q, but table %s has no such column", rpc, f.Name, f.Admin.FromRow, subject),
				"name a column of the subject table in from_row")
		}
	}
}

// canBeUnset reports a field whose absence is a value of its own: proto3
// optional, a message, a oneof member, a list or a map.
func canBeUnset(f codegen.SchemaFieldDef) bool {
	return f.Optional || f.Kind == "message" || f.Kind == "map" || f.Oneof != "" || f.Repeated
}

// adminInputFQ is m's request message's fully-qualified name.
func adminInputFQ(svc codegen.ServiceDef, m codegen.Method) string {
	if m.InputTypeFQ != "" {
		return strings.TrimPrefix(m.InputTypeFQ, ".")
	}
	return svc.Package + "." + m.InputType
}

// migrationTables is every table the project's migrations create, across
// its declared databases, with its columns: nil when the project has no
// migrations to read.
func migrationTables(projectDir string) map[string]map[string]bool {
	dirs := map[string]bool{config.MigrationsDirIn(projectDir): true}
	if dbs, err := config.ProjectDatabases(projectDir); err == nil {
		for _, d := range dbs {
			dirs[d.MigrationsPath()] = true
		}
	}
	var sorted []string
	for d := range dirs {
		sorted = append(sorted, d)
	}
	sort.Strings(sorted)
	var tables map[string]map[string]bool
	for _, d := range sorted {
		parsed, err := database.ParseMigrationsForSchema(filepath.Join(projectDir, filepath.FromSlash(d)))
		if err != nil || len(parsed) == 0 {
			continue
		}
		if tables == nil {
			tables = map[string]map[string]bool{}
		}
		for _, t := range parsed {
			cols := tables[t.Name]
			if cols == nil {
				cols = map[string]bool{}
				tables[t.Name] = cols
			}
			for _, c := range t.Columns {
				cols[c.Name] = true
			}
		}
	}
	return tables
}
