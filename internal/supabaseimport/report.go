package supabaseimport

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
)

// ReportSchema names the JSON document `--json` prints.
const ReportSchema = "forge.import.supabase/v1"

// Modes of a run.
const (
	ModePlan   = "plan"    // catalog reads only
	ModeDryRun = "dry-run" // every translation, nothing written
	ModeWrite  = "write"
)

// Report is what an import did, or would do, and what it left.
type Report struct {
	Schema string `json:"schema"`
	Mode   string `json:"mode"`
	Source Source `json:"source"`

	Tables  []TableRows  `json:"tables"`
	Files   []OutputFile `json:"files"`
	Changes []Change     `json:"schema_changes"`
	// Extensions are recreated by the baseline; ExtensionsLeft are not.
	Extensions     []string          `json:"extensions,omitempty"`
	ExtensionsLeft map[string]string `json:"extensions_left,omitempty"`

	Users      UserPlan      `json:"users"`
	UsersTotal int           `json:"users_total"`
	Buckets    []BucketPlan  `json:"buckets"`
	Storage    StorageResult `json:"storage"`
	RowAccess  []TableAccess `json:"row_access"`

	Functions     []Function `json:"functions"`
	FunctionsMode string     `json:"functions_mode"`

	AuthRoutines   []Routine        `json:"auth_routines,omitempty"`
	AuthTriggers   []Trigger        `json:"auth_triggers,omitempty"`
	CronJobs       []CronJobSummary `json:"cron_jobs,omitempty"`
	RealtimeTables []string         `json:"realtime_tables,omitempty"`
	MFAFactors     int              `json:"mfa_factors,omitempty"`
	StoragePolicy  []Policy         `json:"storage_policies,omitempty"`

	// DataLoaded is set when --data-dsn loaded the rows into a database.
	DataLoaded string `json:"data_loaded_into,omitempty"`

	Left   []LeftItem `json:"left"`
	Verify []string   `json:"verify"`
}

// CronCommandsPath is a private, gitignored artifact, never report content.
const CronCommandsPath = ".forge/import/supabase/cron-jobs.json"

// CronJobSummary deliberately cannot hold SQL, which may embed credentials.
type CronJobSummary struct {
	Name, Schedule string
}

// SummarizeCronJobs copies only public metadata out of the catalog.
func SummarizeCronJobs(jobs []CronJob) []CronJobSummary {
	out := make([]CronJobSummary, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, CronJobSummary{Name: j.Name, Schedule: j.Schedule})
	}
	return out
}

// Source describes the Supabase project read.
type Source struct {
	// Host is the database host and port (never the credentials).
	Host        string   `json:"host"`
	ServerMajor int      `json:"server_major"`
	Schemas     []string `json:"schemas"`
	APIURL      string   `json:"api_url,omitempty"`
}

// TableRows is a table and its row count.
type TableRows struct {
	Table string `json:"table"`
	Rows  int64  `json:"rows"`
}

// OutputFile is a file the import writes.
type OutputFile struct {
	Path string `json:"path"`
	What string `json:"what"`
	// Private files hold credentials or customer data: gitignored, mode 0600
	// (see PrivateNote for Windows).
	Private bool `json:"private"`
	Written bool `json:"written"`
}

// hostOS is a seam for the tests.
var hostOS = runtime.GOOS

// PrivateNote is what keeps a private file private on this host: the one
// wording of the command's help, its summary and the report. Windows has no
// mode bits; internal/atomicfile limits the file with access rights there, on
// a drive that has them.
func PrivateNote() string {
	if hostOS == "windows" {
		return "gitignored; limited to your account, SYSTEM and Administrators where the drive allows it"
	}
	return "gitignored, 0600"
}

// StorageResult is what happened to the objects.
type StorageResult struct {
	Objects    int    `json:"objects"`
	Bytes      int64  `json:"bytes"`
	Downloaded int    `json:"downloaded"`
	Uploaded   int    `json:"uploaded"`
	Skipped    int    `json:"skipped_existing"`
	Note       string `json:"note,omitempty"`
}

// LeftItem is one thing the import did not move.
type LeftItem struct {
	Area string `json:"area"`
	Item string `json:"item"`
	Why  string `json:"why"`
	How  string `json:"how"`
}

// CompileLeft gathers every item the import leaves to a person, from the
// report's own sections. Called once every section is filled.
func (r *Report) CompileLeft() {
	add := func(area, item, why, how string) { r.Left = append(r.Left, LeftItem{area, item, why, how}) }
	for _, c := range r.Changes {
		switch c.Kind {
		case ChangeKeptReference:
			add("schema", c.Object, c.Detail, "edit the baseline migration before `forge generate`")
		case ChangeManagedRef:
			add("schema", c.Object, "dropped: it names a Supabase schema ("+c.Detail+")", "recreate it without auth.*/storage.* if the app needs it")
		}
	}
	for _, rt := range r.AuthRoutines {
		why := "its body calls " + strings.Join(rt.Names, ", ") + ".*, which forge's database does not have"
		if rt.SecurityDefiner {
			why += " (SECURITY DEFINER)"
		}
		add("schema", rt.Schema+"."+rt.Name, why, "port its logic into a handler or worker, then drop it in a migration")
	}
	for _, tg := range r.AuthTriggers {
		add("auth", tg.Table+" trigger "+tg.Name, "nothing fires a trigger on Supabase's tables after the move ("+tg.Definition+")", "run the same logic where the app first sees a new user (a handler, or an identity event)")
	}
	for _, ta := range r.RowAccess {
		switch ta.Access {
		case AccessDenyAll:
			add("row access", ta.Table, "RLS denied every client; denial is unresolved", strings.Join(ta.Notes, " "))
		case AccessHandPort:
			add("row access", ta.Table, plural(len(ta.Policies), "policy does", "policies do")+" not map onto one owner", strings.Join(ta.Notes, " "))
		case AccessNoRLS:
			add("row access", ta.Table, "RLS was off", "declare forge:owner=, forge:public or forge:unscoped (the crud-table-unowned lint asks)")
		}
	}
	if len(r.StoragePolicy) > 0 {
		names := make([]string, len(r.StoragePolicy))
		for i, p := range r.StoragePolicy {
			names[i] = fmt.Sprintf("%q", p.Name)
		}
		add("storage", "storage.objects policies", strings.Join(names, ", ")+" decided who uploads and downloads", "check the caller before blobstore PresignPut/PresignGet in the handler that hands out URLs; a `(storage.foldername(name))[1] = auth.uid()::text` policy is a `<user id>/` key prefix (blobstore.Scoped)")
	}
	for _, b := range r.Buckets {
		if b.FileSizeLimit != nil || len(b.AllowedMimeTypes) > 0 {
			add("storage", "bucket "+b.Source, "Supabase enforced upload limits on it", "set blobstore.PutOptions.MaxBytes and check the content type in the presigning handler")
		}
		if len(b.BadKeys) > 0 {
			add("storage", "bucket "+b.Source, fmt.Sprintf("%d object names are not valid blobstore keys", len(b.BadKeys)), "rename them; they were not copied")
		}
	}
	if r.Storage.Note != "" {
		add("storage", "object bytes", r.Storage.Note, "re-run with SUPABASE_URL and SUPABASE_SERVICE_ROLE_KEY set")
	}
	for _, s := range r.Users.Skipped {
		add("auth", "user "+s.ID, s.Reason, "its rows stay keyed by this id")
	}
	providers := make([]string, 0, len(r.Users.LinksDropped))
	for p := range r.Users.LinksDropped {
		providers = append(providers, p)
	}
	sort.Strings(providers)
	for _, p := range providers {
		add("auth", p+" sign-in", fmt.Sprintf("%d %s identities: forge's identity declares GitHub, Google and Apple", r.Users.LinksDropped[p], p), "these users sign in by address (a password reset or magic link)")
	}
	if r.Users.AppRoles > 0 {
		add("auth", "roles", fmt.Sprintf("%d users carry a role in app_metadata", r.Users.AppRoles), "declare the roles on the identity and add them to the import file's `roles`")
	}
	if r.MFAFactors > 0 {
		add("auth", "MFA", fmt.Sprintf("%d enrolled factors are not carried", r.MFAFactors), "users enrol again on the new identity")
	}
	for _, j := range r.CronJobs {
		add("jobs", "pg_cron "+j.Name, fmt.Sprintf("schedule %#q; SQL omitted because it may contain credentials", j.Schedule), "manually port to a cron worker (`forge scaffold worker`); write mode saves SQL privately at "+CronCommandsPath+" ("+PrivateNote()+"; never commit it)")
	}
	if len(r.RealtimeTables) > 0 {
		add("realtime", strings.Join(r.RealtimeTables, ", "), "in Supabase's realtime publication", "forge has no realtime subscriptions yet: poll, or stream from a server-streaming rpc")
	}
	names := make([]string, 0, len(r.ExtensionsLeft))
	for n := range r.ExtensionsLeft {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		// Supabase's own extensions are in every project; a USE of one
		// (net.http_post, cron.schedule) is already listed as the statement
		// or function that names it.
		if _, own := supabaseOwnExtensions[n]; own {
			continue
		}
		add("schema", "extension "+n, r.ExtensionsLeft[n], "")
	}
	for _, f := range r.Functions {
		switch {
		case r.FunctionsMode == "port":
			add("functions", f.Name, "stubbed: answers 501", "port the body from its copied source")
		case f.UsesSupabase:
			add("functions", f.Name, "kept on Supabase, but it calls Supabase itself: after the import that project no longer holds the data", "port it (`--functions port`), or point its client at the new API")
		}
	}
}

// Markdown renders the report a person reads (docs/import/supabase.md).
// It holds no credentials and no row data: names, counts and policy text.
func (r *Report) Markdown() string {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	p("# Supabase import report\n\n")
	p("Written by `forge project import supabase` (%s). Source: Postgres %d at %s, schemas %s.\n\n",
		r.Mode, r.Source.ServerMajor, r.Source.Host, strings.Join(r.Source.Schemas, ", "))

	p("## Summary\n\n| Area | Moved | Left |\n|---|---|---|\n")
	var rows int64
	for _, t := range r.Tables {
		rows += t.Rows
	}
	p("| Schema | %d tables into one baseline migration; %d statements dropped or rewritten | %d |\n", len(r.Tables), len(r.Changes), r.countLeft("schema"))
	p("| Data | %d rows in %d tables | — |\n", rows, len(r.Tables))
	p("| Auth | %d of %d users (%d with a password, %d social-only, %d with neither) | %d |\n", len(r.Users.Rows), r.UsersTotal, r.Users.WithPassword, r.Users.SocialOnly, r.Users.NoCredential, r.countLeft("auth"))
	p("| Storage | %d buckets, %d objects (%s); %d downloaded, %d uploaded | %d |\n", len(r.Buckets), r.Storage.Objects, humanBytes(r.Storage.Bytes), r.Storage.Downloaded, r.Storage.Uploaded, r.countLeft("storage"))
	p("| Row access | %s | %d |\n", r.accessCounts(), r.countLeft("row access"))
	p("| Edge Functions | %d (%s) | %d |\n", len(r.Functions), r.FunctionsMode, r.countLeft("functions"))
	p("| Jobs, realtime | %s, %s | %d |\n\n", plural(len(r.CronJobs), "pg_cron job", "pg_cron jobs"), plural(len(r.RealtimeTables), "realtime table", "realtime tables"), r.countLeft("jobs")+r.countLeft("realtime"))

	p("## Files\n\n| Path | What | |\n|---|---|---|\n")
	for _, f := range r.Files {
		state := "would write"
		if f.Written {
			state = "written"
		}
		if f.Private {
			state += "; private (" + PrivateNote() + "): never commit it"
		}
		p("| `%s` | %s | %s |\n", f.Path, f.What, state)
	}

	r.schemaSection(&b)
	p("\n## Data\n\n| Table | Rows |\n|---|---|\n")
	for _, t := range r.Tables {
		p("| %s | %d |\n", t.Table, t.Rows)
	}
	if r.DataLoaded != "" {
		p("\nLoaded into %s.\n", r.DataLoaded)
	}

	r.rowAccessSection(&b)
	p("\n## Auth\n\n%d users go into the import file; %d are left out. Passwords keep working (GoTrue's bcrypt hashes import as they are), GitHub and Google links by the provider's stable id, the confirmed flag as `email_verified` (%d unconfirmed).\n", len(r.Users.Rows), len(r.Users.Skipped), r.Users.Unverified)

	p("\n## Storage\n\n| Supabase bucket | forge.Bucket | public | objects | size |\n|---|---|---|---|---|\n")
	for _, bp := range r.Buckets {
		p("| %s | %s | %v | %d | %s |\n", bp.Source, bp.Name, bp.PublicRead, bp.Objects, humanBytes(bp.Bytes))
	}
	if len(r.Buckets) > 0 {
		p("\nDeclare them in each env's main.k:\n\n```kcl\n%s```\n", BucketsKCL(r.Buckets))
	}

	p("\n## Edge Functions\n\n")
	if len(r.Functions) == 0 {
		p("None found.\n")
	}
	for _, f := range r.Functions {
		p("- **%s** (`%s`)", f.Name, f.Entry)
		if len(f.Env) > 0 {
			p(", reads %s", strings.Join(f.Env, ", "))
		}
		if f.UsesSupabase {
			p(", calls Supabase")
		}
		p("\n")
	}
	if len(r.Functions) > 0 && r.FunctionsMode == "keep" {
		p("\nKept on Supabase's edge runtime, shipped by forge (the forge skill adopt/supabase, rung 2):\n\n```kcl\n%s```\n", FunctionsKCL(r.Functions))
	}

	p("\n## Left to do (%d)\n\n", len(r.Left))
	if len(r.Left) > 0 {
		p("| Area | Item | Why | How |\n|---|---|---|---|\n")
		for _, l := range r.Left {
			p("| %s | %s | %s | %s |\n", l.Area, mdCell(l.Item), mdCell(l.Why), mdCell(l.How))
		}
	}

	p("\n## Verify\n\n```bash\n%s\n```\n", strings.Join(r.Verify, "\n"))
	return b.String()
}

// schemaSection writes the report's Schema section.
func (r *Report) schemaSection(b *strings.Builder) {
	p := func(format string, a ...any) { fmt.Fprintf(b, format, a...) }
	p("\n## Schema\n\nThe baseline is pg_dump's schema of %s, with what only Supabase can run taken out:\n\n", strings.Join(r.Source.Schemas, ", "))
	byKind := map[string][]Change{}
	for _, c := range r.Changes {
		byKind[c.Kind] = append(byKind[c.Kind], c)
	}
	kinds := []struct{ kind, title string }{
		{ChangePolicy, "RLS policies (translated under Row access)"},
		{ChangeRLS, "ENABLE ROW LEVEL SECURITY switches"},
		{ChangeAuthFK, "foreign keys into auth.* (the column keeps the user's id, which the identity import keeps as the token's `sub`)"},
		{ChangeAuthDefault, "column defaults calling auth.* (forge:owner stamps the owner column from the caller instead)"},
		{ChangePublication, "realtime publication statements"},
		{ChangeManagedRef, "other statements naming a Supabase schema"},
		{ChangeAuthRoutine, "functions kept whose bodies call auth.* (they fail when called)"},
		{ChangeKeptReference, "statements to edit by hand"},
	}
	for _, k := range kinds {
		cs := byKind[k.kind]
		if len(cs) == 0 {
			continue
		}
		p("- **%d %s**:", len(cs), k.title)
		seen := map[string]int{}
		var objects []string
		for _, c := range cs {
			o := firstNonEmpty(c.Object, c.Detail)
			if seen[o] == 0 {
				objects = append(objects, o)
			}
			seen[o]++
		}
		for _, o := range objects {
			if seen[o] > 1 {
				p(" %#q ×%d", o, seen[o])
			} else {
				p(" %#q", o)
			}
		}
		p("\n")
	}
	if len(r.Extensions) > 0 {
		p("- Extensions recreated in schema `extensions`: %s. Supabase's search_path includes `extensions`; a function body that calls one of their functions unqualified needs `extensions.` in front.\n", strings.Join(r.Extensions, ", "))
	}

}

// rowAccessSection writes the report's Row access section.
func (r *Report) rowAccessSection(b *strings.Builder) {
	p := func(format string, a ...any) { fmt.Fprintf(b, format, a...) }
	p("\n## Row access\n\nForge declares row ownership on the table (`COMMENT ON TABLE t IS 'forge:owner=<path>'`), and the generated CRUD scopes every read and write to the caller: the forge skill db/crud-overrides.\n\n")
	p("| Table | Supabase RLS | forge |\n|---|---|---|\n")
	for _, ta := range r.RowAccess {
		marker := "—"
		if ta.Marker != "" {
			marker = fmt.Sprintf("%#q", ta.Marker)
		}
		p("| %s | %s (%s) | %s |\n", ta.Table, ta.Access, plural(len(ta.Policies), "policy", "policies"), marker)
	}
	for _, ta := range r.RowAccess {
		if ta.Access != AccessHandPort && len(ta.Notes) == 0 {
			continue
		}
		p("\n### %s (%s)\n\n", ta.Table, ta.Access)
		for _, n := range ta.Notes {
			p("%s\n\n", n)
		}
		for _, pol := range ta.Policies {
			p("- %q %s to %s:", pol.Name, pol.Command, strings.Join(pol.Roles, ","))
			if pol.Using != "" {
				p(" USING %#q", oneLine(pol.Using))
			}
			if pol.WithCheck != "" {
				p(" WITH CHECK %#q", oneLine(pol.WithCheck))
			}
			p("\n")
		}
	}
	if r.hasOwner() {
		p("\nA `forge:owner=` table needs a `crud.OwnerResolver` provider in internal/app/providers.go; `forge generate` names it and prints it until it exists. The user kind is the caller's `claims.UserID`, which is the Supabase user id the identity import kept.\n")
	}

}

func (r *Report) countLeft(area string) int {
	n := 0
	for _, l := range r.Left {
		if l.Area == area {
			n++
		}
	}
	return n
}

func (r *Report) hasOwner() bool {
	for _, ta := range r.RowAccess {
		if ta.Access == AccessOwner {
			return true
		}
	}
	return false
}

func (r *Report) accessCounts() string {
	counts := map[Access]int{}
	for _, ta := range r.RowAccess {
		counts[ta.Access]++
	}
	var parts []string
	for _, a := range []Access{AccessOwner, AccessPublicRead, AccessDenyAll, AccessHandPort, AccessNoRLS} {
		if counts[a] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[a], a))
		}
	}
	if len(parts) == 0 {
		return "no tables"
	}
	return strings.Join(parts, ", ")
}

func mdCell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", `\|`), "\n", " ")
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// plural is "1 policy does" / "3 policies do".
func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
