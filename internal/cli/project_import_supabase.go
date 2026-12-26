// File: internal/cli/project_import_supabase.go
//
// `forge project import supabase`: move a Supabase project into this forge
// project — rung 6 of the adoption ladder, where the app leaves Supabase. The
// keep-Supabase rungs (release records, the functions preset, telemetry) are
// the adopt/supabase skill and need no import; the forge skill
// migrate/supabase offers both.
//
// ONE COMMAND, THREE DEPTHS. --plan reads the catalog and prints what would
// move (no pg_dump, nothing written). --dry-run runs every translation —
// pg_dump, the schema rewrite, the user mapping — and prints the same report,
// still writing nothing. Without either it writes.
//
// WHAT GOES WHERE, and why. Schema is a forge migration (migrations are the
// source of truth), so it lands in db/migrations, committed. Row data, the
// users' password hashes and the storage objects are customer data and
// credentials: they land under .forge/import/supabase/ (gitignored), mode
// 0600, and reach a database or a bucket only through an explicit flag
// (--data-dsn, --upload-endpoint) or `forge cloud identity import`. The report
// (docs/import/supabase.md) holds names, counts and policy text, never a row.
//
// The translations themselves are internal/supabaseimport's pure functions;
// this file reads, writes and runs the docker'd postgres tools.

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/database"
	"github.com/reliant-labs/forge/internal/migrationver"
	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/internal/supabaseimport"
	"github.com/reliant-labs/forge/pkg/blobstore"
)

// newProjectImportCmd is `forge project import`: bring another platform's
// project into this one.
func newProjectImportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Import another platform's project into this forge project (supabase)",
		Long: `Import another platform's project into this forge project: its schema as a
forge migration, its data, users, files and access rules.

Keeping the platform and adding forge around it is adoption, not import:
'forge skill load adopt'.`,
	}
	cmd.AddCommand(newProjectImportSupabaseCmd())
	return cmdutil.StrictGroup(cmd)
}

// Environment variables the import reads. Credentials come from the
// environment only, never a flag, so they never show in `ps`.
const (
	envSupabaseDBURL      = "SUPABASE_DB_URL"
	envSupabaseURL        = "SUPABASE_URL"
	envSupabaseServiceKey = "SUPABASE_SERVICE_ROLE_KEY"
	envUploadAccessKey    = "AWS_ACCESS_KEY_ID"
	envUploadSecretKey    = "AWS_SECRET_ACCESS_KEY"
)

// supabaseImportDir is where the private artifacts go, under the project root.
const supabaseImportDir = ".forge/import/supabase"

// supabaseReportPath is the committed report, under the project root.
const supabaseReportPath = "docs/import/supabase.md"

type supabaseImportOptions struct {
	DBURL          string
	APIURL         string
	ServiceKey     string
	Source         string
	FunctionsDir   string
	Functions      string // keep | port
	Service        string
	Plan, DryRun   bool
	Force          bool
	JSON           bool
	DataDSN        string
	UploadEndpoint string
	UploadRegion   string
	Image          string
}

func newProjectImportSupabaseCmd() *cobra.Command {
	var opts supabaseImportOptions
	cmd := &cobra.Command{
		Use:   "supabase",
		Short: "Import a Supabase project: schema, data, Auth users, Storage, RLS as forge:owner, Edge Functions",
		Long: `Import a Supabase project into this forge project, leaving Supabase.

Run --plan first (reads only), then --dry-run (runs every translation, writes
nothing), then the import itself. Keeping Supabase and adding forge's releases,
gates and telemetry around it needs no import: 'forge skill load adopt/supabase'.
'forge skill load migrate/supabase' compares the two paths.

What it reads: the project's Postgres (` + envSupabaseDBURL + ` or --db-url; use the
session-mode connection string, port 5432 — the transaction pooler cannot run
pg_dump), and for Storage's bytes the API (` + envSupabaseURL + ` and
` + envSupabaseServiceKey + ` in the environment, never a flag).

What it writes:
  db/migrations/<v>_supabase_baseline.up.sql
      the schema of the project's own schemas (public, and any other that is
      not Supabase's), pg_dump'd and translated: RLS policies and switches,
      foreign keys into auth.users, DEFAULT auth.uid() and the realtime
      publication come out; extensions used from the 'extensions' schema are
      recreated there. Auth and Storage's own schemas are not carried.
  db/migrations/<v+1>_supabase_row_access.up.sql
      RLS translated to forge's declared row ownership:
        auth.uid() = user_id on every policy        -> forge:owner=user_id
        EXISTS (… parent p … p.owner_id = auth.uid()) -> forge:owner=parent_id>owner_id
        SELECT USING (true) only                    -> forge:public
        RLS on, no policy                           -> forge:unscoped
      Everything else is listed in the report, verbatim, to port by hand.
  .forge/import/supabase/   customer data and hashes (` + supabaseimport.PrivateNote() + `)
      data.sql       every row of those schemas (COPY), loaded by --data-dsn
      users.jsonl    the identity import file: same user ids, bcrypt hashes,
                     confirmed flags, GitHub/Google links
      storage/<bucket>/<key>  the objects, when the API key is set
  docs/import/supabase.md
      what moved, what is left and why, and the commands that verify it.

Edge Functions (--functions):
  keep  (default) they stay on Supabase's edge runtime and forge ships them
        through forge.platforms.supabase (the report has the KCL).
  port  writes internal/handlers/<--service>/edge_functions.go: a 501 stub per
        function, mounted at /functions/v1/<name> by RegisterEdgeFunctions,
        with each function's source copied to docs/import/supabase/functions/.

Then:
  --data-dsn <postgres://…>   migrate that database with forge's migrator and
                              load the rows (tables must be empty)
  --upload-endpoint <url>     put the objects into S3-compatible buckets named
                              as the report maps them (dev MinIO, forge.BucketOnS3),
                              with ` + envUploadAccessKey + `/` + envUploadSecretKey + `
  forge cloud identity import <env> --file .forge/import/supabase/users.jsonl --dry-run

Re-running is safe: it refuses to write over an earlier import's migrations
unless --force, which rewrites them under the same versions.

Examples:
  SUPABASE_DB_URL=postgres://postgres:…@db.<ref>.supabase.co:5432/postgres \
    forge project import supabase --plan
  forge project import supabase --dry-run
  SUPABASE_URL=… SUPABASE_SERVICE_ROLE_KEY=… \
    forge project import supabase --data-dsn postgres://postgres:postgres@localhost:5432/app_dev`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.DBURL == "" {
				opts.DBURL = os.Getenv(envSupabaseDBURL)
			}
			if opts.APIURL == "" {
				opts.APIURL = os.Getenv(envSupabaseURL)
			}
			opts.ServiceKey = os.Getenv(envSupabaseServiceKey)
			return runImportSupabase(cmd.Context(), cmd.OutOrStdout(), opts)
		},
	}
	f := cmd.Flags()
	f.StringVar(&opts.DBURL, "db-url", "", "The Supabase project's Postgres URL (default $"+envSupabaseDBURL+"); session mode, port 5432")
	f.StringVar(&opts.APIURL, "api-url", "", "The Supabase project's API URL, for Storage bytes (default $"+envSupabaseURL+"); the key is read from $"+envSupabaseServiceKey)
	f.StringVar(&opts.Source, "source", "", "The Supabase repo, for supabase/config.toml and the Edge Functions (default: the project root)")
	f.StringVar(&opts.FunctionsDir, "functions-dir", "", "The Edge Functions directory, relative to --source (default supabase/functions)")
	f.StringVar(&opts.Functions, "functions", "keep", "Edge Functions: keep (on Supabase, shipped by forge's preset) or port (handler stubs on --service)")
	f.StringVar(&opts.Service, "service", "", "With --functions port: the forge service whose handler package gets the stubs")
	f.BoolVar(&opts.Plan, "plan", false, "Read the catalog and print what would move; no pg_dump, nothing written")
	f.BoolVar(&opts.DryRun, "dry-run", false, "Run every translation (pg_dump included) and print the report; nothing written")
	f.BoolVar(&opts.Force, "force", false, "Rewrite an earlier import's migrations and stubs")
	f.BoolVar(&opts.JSON, "json", false, "Print the report as one "+supabaseimport.ReportSchema+" document")
	f.StringVar(&opts.DataDSN, "data-dsn", "", "Migrate this postgres:// database with forge's migrator and load the rows into it (its tables must be empty)")
	f.StringVar(&opts.UploadEndpoint, "upload-endpoint", "", "Upload the objects to this S3-compatible endpoint (http://127.0.0.1:9000 for dev MinIO); credentials from $"+envUploadAccessKey+"/$"+envUploadSecretKey)
	f.StringVar(&opts.UploadRegion, "upload-region", "us-east-1", "Region for --upload-endpoint")
	f.StringVar(&opts.Image, "image", "", "Postgres image pg_dump and psql run in (default postgres:<server major>-alpine)")
	return cmd
}

func runImportSupabase(ctx context.Context, w io.Writer, opts supabaseImportOptions) error {
	if err := validateImportOptions(opts); err != nil {
		return err
	}
	root, err := cmdutil.FindProjectRoot()
	if err != nil {
		return err
	}
	if root == "" {
		return errors.New("no forge project here (no forge.yaml): create one first — `forge project new <name>` — and run the import inside it")
	}
	migDir, err := selectMigrationsDir("")
	if err != nil {
		return err
	}
	if h, ok, herr := projectMigrationHook(migDir); herr != nil {
		return herr
	} else if ok {
		return refuseUnderMigrationHook("import supabase", h, "the import writes forge migrations; set database.migrations.tool to forge first")
	}
	if opts.Source == "" {
		opts.Source = root
	}
	needsDocker := !opts.Plan
	if needsDocker {
		if _, err := lookPathDocker(); err != nil {
			return err
		}
	}

	db, err := database.ConnectDB(ctx, opts.DBURL)
	if err != nil {
		return fmt.Errorf("--db-url: %w", err)
	}
	defer func() { _ = db.Close() }()
	cat, err := supabaseimport.New(supabaseimport.Deps{DB: db}).ReadCatalog(ctx)
	if err != nil {
		return err
	}
	supabaseimport.SetProjectSchemas(cat.Schemas)
	fns, err := supabaseimport.ScanFunctions(opts.Source, opts.FunctionsDir)
	if err != nil {
		return err
	}

	mode := supabaseimport.ModeWrite
	switch {
	case opts.Plan:
		mode = supabaseimport.ModePlan
	case opts.DryRun:
		mode = supabaseimport.ModeDryRun
	}
	rep := &supabaseimport.Report{
		Schema:        supabaseimport.ReportSchema,
		Mode:          mode,
		Source:        supabaseimport.Source{Host: dsnHost(opts.DBURL), ServerMajor: cat.ServerMajor, Schemas: cat.Schemas, APIURL: opts.APIURL},
		Users:         supabaseimport.MapUsers(cat.Users, cat.Identities),
		UsersTotal:    len(cat.Users),
		Buckets:       supabaseimport.PlanBuckets(cat.Buckets, cat.Objects),
		RowAccess:     supabaseimport.TranslateRowAccess(cat),
		Functions:     fns,
		FunctionsMode: opts.Functions,
		AuthRoutines:  cat.AuthRoutines, AuthTriggers: cat.AuthTriggers,
		CronJobs: supabaseimport.SummarizeCronJobs(cat.CronJobs), RealtimeTables: cat.RealtimeTables,
		MFAFactors: cat.MFAFactors, StoragePolicy: cat.StoragePolicies,
	}
	for _, t := range cat.Tables {
		rep.Tables = append(rep.Tables, supabaseimport.TableRows{Table: t.QualifiedName(), Rows: t.Rows})
	}
	for _, o := range cat.Objects {
		rep.Storage.Objects++
		rep.Storage.Bytes += o.Size
	}

	files, err := planImportFiles(root, migDir, opts, rep, cat)
	if err != nil {
		return err
	}

	image := opts.Image
	if image == "" {
		image = fmt.Sprintf("postgres:%d-alpine", cat.ServerMajor)
	}
	contents := map[string][]byte{}
	if !opts.Plan {
		if err := translateImport(ctx, opts, image, cat, rep, files, contents); err != nil {
			return err
		}
	}
	if rep.Storage.Objects > 0 && (opts.APIURL == "" || opts.ServiceKey == "") {
		rep.Storage.Note = fmt.Sprintf("%d objects not downloaded: $%s and $%s are not both set", rep.Storage.Objects, envSupabaseURL, envSupabaseServiceKey)
	}
	rep.Verify = importVerifyCommands(rep, files, opts)

	if mode == supabaseimport.ModeWrite {
		run := importRun{root: root, opts: opts, image: image, cat: cat, rep: rep, files: files}
		if err := run.write(ctx, w, contents); err != nil {
			return err
		}
	}
	rep.CompileLeft()
	if mode == supabaseimport.ModeWrite {
		markWritten(rep, supabaseReportPath) // before rendering: the report lists itself
		if err := writeSupabaseImportFile(filepath.Join(root, supabaseReportPath), []byte(rep.Markdown()), false); err != nil {
			return err
		}
	}
	if opts.JSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	printImportSummary(w, rep)
	return nil
}

// validateImportOptions refuses a flag combination before anything is read.
func validateImportOptions(opts supabaseImportOptions) error {
	if opts.Plan && opts.DryRun {
		return errors.New("--plan and --dry-run are two depths of the same preview: pick one")
	}
	if opts.Functions != "keep" && opts.Functions != "port" {
		return fmt.Errorf("--functions must be keep or port, not %q", opts.Functions)
	}
	if opts.Functions == "port" && opts.Service == "" {
		return errors.New("--functions port needs --service <name>: the handler package the stubs go into")
	}
	if opts.DBURL == "" {
		return fmt.Errorf("no Supabase database: set $%s or --db-url (Project Settings → Database → Connection string, session mode)", envSupabaseDBURL)
	}
	if err := checkImportDSN("--db-url", opts.DBURL); err != nil {
		return err
	}
	if opts.DataDSN != "" {
		if err := checkImportDSN("--data-dsn", opts.DataDSN); err != nil {
			return err
		}
	}
	return nil
}

// importFiles are the paths one import writes, relative to the project root.
type importFiles struct {
	Baseline, RowAccess   string
	Data, Users, Storage  string
	Stubs, FunctionsRef   string
	baselineV, rowAccessV string
}

// planImportFiles allocates the migration versions (reusing an earlier
// import's under --force) and lists every file in the report.
func planImportFiles(root, migDir string, opts supabaseImportOptions, rep *supabaseimport.Report, cat *supabaseimport.Catalog) (importFiles, error) {
	rel := func(p string) string {
		r, err := filepath.Rel(root, p)
		if err != nil {
			return p
		}
		return filepath.ToSlash(r)
	}
	var f importFiles
	prior, err := priorImportVersions(migDir)
	if err != nil {
		return f, err
	}
	if len(prior) > 0 && !opts.Force && !opts.Plan && !opts.DryRun {
		return f, fmt.Errorf("an earlier Supabase import is already in %s (%s): re-run with --force to rewrite it under the same versions", rel(migDir), strings.Join(sortedValues(prior), ", "))
	}
	if v, ok := prior["baseline"]; ok {
		f.baselineV = v
	}
	if v, ok := prior["row_access"]; ok {
		f.rowAccessV = v
	}
	if f.baselineV == "" || f.rowAccessV == "" {
		vs, err := migrationver.NextN(migDir, 2)
		if err != nil {
			return f, err
		}
		if f.baselineV == "" {
			f.baselineV = vs[0]
		}
		if f.rowAccessV == "" {
			f.rowAccessV = vs[1]
		}
	}
	f.Baseline = rel(filepath.Join(migDir, f.baselineV+"_supabase_baseline.up.sql"))
	f.RowAccess = rel(filepath.Join(migDir, f.rowAccessV+"_supabase_row_access.up.sql"))
	f.Data = supabaseImportDir + "/data.sql"
	f.Users = supabaseImportDir + "/users.jsonl"
	f.Storage = supabaseImportDir + "/storage"
	rep.Files = append(rep.Files,
		supabaseimport.OutputFile{Path: f.Baseline, What: "schema baseline migration"},
	)
	if supabaseimport.RowAccessMigration(rep.RowAccess, cat) != "" {
		rep.Files = append(rep.Files, supabaseimport.OutputFile{Path: f.RowAccess, What: "row access (forge:owner, forge:public, forge:unscoped)"})
	}
	rep.Files = append(rep.Files,
		supabaseimport.OutputFile{Path: f.Data, What: fmt.Sprintf("rows of %d tables", len(cat.Tables)), Private: true},
		supabaseimport.OutputFile{Path: f.Users, What: fmt.Sprintf("identity import file, %d users", len(rep.Users.Rows)), Private: true},
	)
	if len(cat.CronJobs) > 0 {
		rep.Files = append(rep.Files, supabaseimport.OutputFile{Path: supabaseimport.CronCommandsPath, What: "cron SQL for manual porting; may contain credentials", Private: true})
	}
	if rep.Storage.Objects > 0 {
		rep.Files = append(rep.Files, supabaseimport.OutputFile{Path: f.Storage + "/", What: fmt.Sprintf("%d objects", rep.Storage.Objects), Private: true})
	}
	if opts.Functions == "port" && len(rep.Functions) > 0 {
		svcDir := filepath.Join(root, "internal", "handlers", naming.ServicePackage(opts.Service))
		if _, err := os.Stat(svcDir); err != nil {
			return f, fmt.Errorf("--service %s: no handler package at %s (scaffold it first: forge scaffold service %s)", opts.Service, rel(svcDir), opts.Service)
		}
		f.Stubs = rel(filepath.Join(svcDir, supabaseimport.EdgeStubsFile))
		f.FunctionsRef = "docs/import/supabase/functions"
		if _, err := os.Stat(filepath.Join(root, f.Stubs)); err == nil && !opts.Force && !opts.Plan && !opts.DryRun {
			return f, fmt.Errorf("%s exists: re-run with --force to rewrite it", f.Stubs)
		}
		rep.Files = append(rep.Files,
			supabaseimport.OutputFile{Path: f.Stubs, What: fmt.Sprintf("%d Edge Function stubs", len(rep.Functions))},
			supabaseimport.OutputFile{Path: f.FunctionsRef + "/", What: "the functions' source, for porting"},
		)
	}
	rep.Files = append(rep.Files, supabaseimport.OutputFile{Path: supabaseReportPath, What: "this report"})
	return f, nil
}

// priorImportVersions finds an earlier import's migrations: kind → version.
func priorImportVersions(migDir string) (map[string]string, error) {
	out := map[string]string{}
	entries, err := os.ReadDir(migDir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		for _, kind := range []string{"baseline", "row_access"} {
			suffix := "_supabase_" + kind + ".up.sql"
			if strings.HasSuffix(e.Name(), suffix) {
				out[kind] = strings.TrimSuffix(e.Name(), suffix)
			}
		}
	}
	return out, nil
}

// translateImport runs pg_dump and every translation, into contents.
func translateImport(ctx context.Context, opts supabaseImportOptions, image string, cat *supabaseimport.Catalog, rep *supabaseimport.Report, files importFiles, contents map[string][]byte) error {
	schemaFlags := []string{"--schema-only", "--no-owner", "--no-privileges"}
	dataFlags := []string{"--data-only", "--no-owner", "--no-privileges"}
	for _, s := range cat.Schemas {
		schemaFlags = append(schemaFlags, "--schema="+s)
		dataFlags = append(dataFlags, "--schema="+s)
	}
	dump, err := pgToolInDocker(ctx, image, opts.DBURL, runtime.GOOS, "pg_dump", schemaFlags, nil)
	if err != nil {
		return err
	}
	sr := supabaseimport.TranslateSchema(squashBaseline(string(dump)), cat)
	rep.Changes, rep.Extensions = sr.Changes, sr.Extensions
	if len(sr.ExtensionsLeft) > 0 {
		rep.ExtensionsLeft = sr.ExtensionsLeft
	}
	contents[files.Baseline] = []byte(baselineHeader(cat) + sr.SQL)
	if ra := supabaseimport.RowAccessMigration(rep.RowAccess, cat); ra != "" {
		contents[files.RowAccess] = []byte("-- Row access translated from the Supabase project's RLS policies by\n-- `forge project import supabase`; docs/import/supabase.md lists what was not.\n\n" + ra)
	}
	data, err := pgToolInDocker(ctx, image, opts.DBURL, runtime.GOOS, "pg_dump", dataFlags, nil)
	if err != nil {
		return err
	}
	contents[files.Data] = data
	var users bytes.Buffer
	if err := supabaseimport.WriteImportFile(&users, rep.Users.Rows); err != nil {
		return fmt.Errorf("the identity import file: %w", err)
	}
	contents[files.Users] = users.Bytes()
	if files.Stubs != "" {
		contents[files.Stubs] = []byte(supabaseimport.PortStubs(naming.ServicePackage(opts.Service), rep.Functions, files.FunctionsRef))
	}
	return nil
}

func baselineHeader(cat *supabaseimport.Catalog) string {
	return fmt.Sprintf(`-- Imported from a Supabase project by `+"`forge project import supabase`"+`: the schema of
-- %s, as pg_dump %d wrote it (--schema-only --no-owner --no-privileges).
-- Supabase's own schemas (auth, storage, realtime, …) are not here. What was
-- dropped or rewritten, and why, is listed in docs/import/supabase.md.

`, strings.Join(cat.Schemas, ", "), cat.ServerMajor)
}

// importRun is one import's inputs and the report it fills.
type importRun struct {
	root  string
	opts  supabaseImportOptions
	image string
	cat   *supabaseimport.Catalog
	rep   *supabaseimport.Report
	files importFiles
}

// write writes the files, then runs the steps that reach outside the
// project: the storage copy, the upload, the data load.
func (run importRun) write(ctx context.Context, w io.Writer, contents map[string][]byte) error {
	root, opts, image, cat, rep, files := run.root, run.opts, run.image, run.cat, run.rep, run.files
	private := map[string]bool{files.Data: true, files.Users: true, supabaseimport.CronCommandsPath: true}
	if len(cat.CronJobs) > 0 {
		body, err := json.Marshal(cat.CronJobs)
		if err != nil {
			return err
		}
		contents[supabaseimport.CronCommandsPath] = body
	}
	for path, body := range contents {
		if err := writeSupabaseImportFile(filepath.Join(root, path), body, private[path]); err != nil {
			return err
		}
		markWritten(rep, path)
	}
	if files.FunctionsRef != "" {
		for _, f := range rep.Functions {
			if err := copyTree(filepath.Join(opts.Source, f.Dir), filepath.Join(root, files.FunctionsRef, f.Name)); err != nil {
				return fmt.Errorf("copy function %s: %w", f.Name, err)
			}
		}
		markWritten(rep, files.FunctionsRef+"/")
	}
	if rep.Storage.Objects > 0 && opts.APIURL != "" && opts.ServiceKey != "" {
		if err := copyStorage(ctx, w, root, opts, cat, rep, files); err != nil {
			return err
		}
		markWritten(rep, files.Storage+"/")
	}
	if opts.DataDSN != "" {
		if err := loadImportedData(ctx, w, root, opts, image, cat, contents[files.Data]); err != nil {
			return err
		}
		rep.DataLoaded = dsnHost(opts.DataDSN)
	}
	return nil
}

// copyStorage downloads every object into the private storage directory and,
// with --upload-endpoint, puts it into the mapped bucket.
func copyStorage(ctx context.Context, w io.Writer, root string, opts supabaseImportOptions, cat *supabaseimport.Catalog, rep *supabaseimport.Report, files importFiles) error {
	names := map[string]string{}
	bad := map[string]bool{}
	for _, b := range rep.Buckets {
		names[b.Source] = b.Name
		for _, k := range b.BadKeys {
			bad[b.Source+"\x00"+k] = true
		}
	}
	stores := map[string]*blobstore.S3{}
	if opts.UploadEndpoint != "" {
		ak, sk := os.Getenv(envUploadAccessKey), os.Getenv(envUploadSecretKey)
		if ak == "" || sk == "" {
			return fmt.Errorf("--upload-endpoint needs $%s and $%s", envUploadAccessKey, envUploadSecretKey)
		}
		for _, b := range rep.Buckets {
			s, err := blobstore.NewS3(blobstore.S3Config{Endpoint: opts.UploadEndpoint, Region: opts.UploadRegion, Bucket: b.Name, AccessKeyID: ak, SecretAccessKey: sk, PathStyle: true})
			if err != nil {
				return fmt.Errorf("bucket %s: %w", b.Name, err)
			}
			stores[b.Source] = s
		}
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	for _, o := range cat.Objects {
		if bad[o.Bucket+"\x00"+o.Name] {
			continue
		}
		local := filepath.Join(root, files.Storage, names[o.Bucket], filepath.FromSlash(o.Name))
		if err := os.MkdirAll(filepath.Dir(local), 0o700); err != nil {
			return err
		}
		if err := atomicfile.WriteFunc(local, 0o600, func(dst io.Writer) error {
			_, err := supabaseimport.DownloadObject(ctx, client, opts.APIURL, opts.ServiceKey, o.Bucket, o.Name, dst)
			return err
		}); err != nil {
			return err
		}
		rep.Storage.Downloaded++
		store := stores[o.Bucket]
		if store == nil {
			continue
		}
		info, err := os.Stat(local)
		if err != nil {
			return err
		}
		if existing, err := store.Stat(ctx, o.Name); err == nil && existing.Size == info.Size() {
			rep.Storage.Skipped++
			continue
		}
		body, err := os.Open(local)
		if err != nil {
			return err
		}
		_, perr := store.PutObject(ctx, o.Name, body, blobstore.PutObjectOptions{ContentType: o.ContentType, ContentLength: info.Size()})
		_ = body.Close()
		if perr != nil {
			return fmt.Errorf("upload %s/%s: %w", names[o.Bucket], o.Name, perr)
		}
		rep.Storage.Uploaded++
	}
	_, _ = fmt.Fprintf(w, "Storage: %d objects downloaded, %d uploaded, %d already there\n", rep.Storage.Downloaded, rep.Storage.Uploaded, rep.Storage.Skipped)
	return nil
}

// loadImportedData migrates the target with forge's migrator (the import's
// baseline included), refuses a target whose tables hold rows, then loads
// the data in one transaction.
func loadImportedData(ctx context.Context, w io.Writer, root string, opts supabaseImportOptions, image string, cat *supabaseimport.Catalog, data []byte) error {
	migDir, err := selectMigrationsDir("")
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "Migrating %s with forge's migrator...\n", dsnHost(opts.DataDSN))
	if err := runMigrateUp(w, opts.DataDSN, migDir); err != nil {
		return fmt.Errorf("--data-dsn: migrate: %w", err)
	}
	target, err := database.ConnectDB(ctx, opts.DataDSN)
	if err != nil {
		return fmt.Errorf("--data-dsn: %w", err)
	}
	defer func() { _ = target.Close() }()
	var full []string
	for _, t := range cat.Tables {
		var n int64
		q := "SELECT count(*) FROM " + pgIdent(t.Schema) + "." + pgIdent(t.Name)
		if err := target.QueryRowContext(ctx, q).Scan(&n); err != nil {
			return fmt.Errorf("--data-dsn: count %s: %w", t.QualifiedName(), err)
		}
		if n > 0 {
			full = append(full, fmt.Sprintf("%s (%d)", t.QualifiedName(), n))
		}
	}
	if len(full) > 0 {
		return fmt.Errorf("--data-dsn: the import loads into empty tables only, and these hold rows: %s", strings.Join(full, ", "))
	}
	_, _ = fmt.Fprintf(w, "Loading %d rows...\n", cat.TotalRows())
	flags := []string{"--quiet", "--no-psqlrc", "-v", "ON_ERROR_STOP=1", "--single-transaction", "--file=-"}
	if _, err := pgToolInDocker(ctx, image, opts.DataDSN, runtime.GOOS, "psql", flags, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("--data-dsn: load: %w", err)
	}
	return nil
}

func importVerifyCommands(rep *supabaseimport.Report, files importFiles, opts supabaseImportOptions) []string {
	n := cmdutil.Name()
	cmds := []string{
		"# the baseline builds: generate applies db/migrations to a throwaway postgres and projects the ORM",
		n + " generate",
		n + " lint --migration-safety",
	}
	if opts.DataDSN == "" {
		cmds = append(cmds, "# load the rows into a dev database (migrates it first; its tables must be empty)",
			n+" project import supabase --force --data-dsn postgres://…")
	}
	cmds = append(cmds,
		"# users: rehearse on the dev identity, then dry-run against the target env",
		n+" cloud identity import dev --file "+files.Users,
		n+" cloud identity import <env> --file "+files.Users+" --dry-run --report users-dry.jsonl",
	)
	if len(rep.Buckets) > 0 && opts.UploadEndpoint == "" {
		cmds = append(cmds, "# objects: declare the buckets (report, Storage), `forge env up dev`, then",
			"AWS_ACCESS_KEY_ID=… AWS_SECRET_ACCESS_KEY=… "+n+" project import supabase --force --upload-endpoint http://127.0.0.1:<minio port>")
	}
	cmds = append(cmds, "# every RLS-scoped table: a second user cannot read the first one's rows",
		n+" project audit")
	return cmds
}

func printImportSummary(w io.Writer, rep *supabaseimport.Report) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	switch rep.Mode {
	case supabaseimport.ModePlan:
		p("Supabase import plan (read only: nothing written)\n\n")
	case supabaseimport.ModeDryRun:
		p("Supabase import dry run (every translation ran; nothing written)\n\n")
	default:
		p("Supabase import\n\n")
	}
	var rows int64
	for _, t := range rep.Tables {
		rows += t.Rows
	}
	p("  Source      Postgres %d at %s, schemas %s\n", rep.Source.ServerMajor, rep.Source.Host, strings.Join(rep.Source.Schemas, ", "))
	if rep.Mode == supabaseimport.ModePlan {
		p("  Schema      %d tables → one baseline migration (run --dry-run to see what is dropped)\n", len(rep.Tables))
	} else {
		p("  Schema      %d tables → one baseline migration; %d statements dropped or rewritten\n", len(rep.Tables), len(rep.Changes))
	}
	p("  Data        %d rows\n", rows)
	p("  Auth        %d of %d users (%d with a password, %d social-only, %d with neither); %d left out\n",
		len(rep.Users.Rows), rep.UsersTotal, rep.Users.WithPassword, rep.Users.SocialOnly, rep.Users.NoCredential, len(rep.Users.Skipped))
	p("  Storage     %d buckets, %d objects", len(rep.Buckets), rep.Storage.Objects)
	if rep.Storage.Downloaded > 0 {
		p(", %d downloaded, %d uploaded", rep.Storage.Downloaded, rep.Storage.Uploaded)
	}
	p("\n")
	for _, ta := range rep.RowAccess {
		marker := ""
		if ta.Marker != "" {
			marker = "  " + ta.Marker
			if word, _, ok := strings.Cut(strings.TrimPrefix(ta.Marker, "forge:"), ":"); ok {
				marker = "  forge:" + word // forge:public / forge:unscoped: the reason is in the report
			}
		}
		p("  RLS         %-28s %-12s%s\n", ta.Table, ta.Access, marker)
	}
	p("  Functions   %d (%s)\n", len(rep.Functions), rep.FunctionsMode)
	if rep.DataLoaded != "" {
		p("  Loaded      rows into %s\n", rep.DataLoaded)
	}
	p("\nFiles:\n")
	for _, f := range rep.Files {
		state := "would write"
		if f.Written {
			state = "wrote"
		}
		extra := ""
		if f.Private {
			extra = "  (private: " + supabaseimport.PrivateNote() + ")"
		}
		p("  %-11s %s%s\n", state, f.Path, extra)
	}
	if len(rep.Left) > 0 {
		p("\nLeft to do (%d):\n", len(rep.Left))
		for _, l := range rep.Left {
			p("  [%s] %s: %s\n", l.Area, l.Item, l.Why)
		}
	}
	p("\nVerify:\n")
	for _, c := range rep.Verify {
		p("  %s\n", c)
	}
	if rep.Mode == supabaseimport.ModeWrite {
		p("\nThe full report: %s\n", supabaseReportPath)
	}
}

func markWritten(rep *supabaseimport.Report, path string) {
	for i := range rep.Files {
		if rep.Files[i].Path == path {
			rep.Files[i].Written = true
		}
	}
}

// writeSupabaseImportFile writes body atomically; a private file is 0600 in a 0700
// directory. On Windows the file is limited, the directory is not
// (supabaseimport.PrivateNote).
func writeSupabaseImportFile(path string, body []byte, private bool) error {
	dirMode, mode := os.FileMode(0o755), os.FileMode(0o644)
	if private {
		dirMode, mode = 0o700, 0o600
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	return atomicfile.WriteFile(path, body, mode)
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return atomicfile.WriteFile(target, raw, 0o644)
	})
}

// checkImportDSN accepts a postgres:// URL, the form the docker'd tools read.
func checkImportDSN(flag, dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" {
		return fmt.Errorf("%s must be a postgres://user:pass@host:port/dbname URL", flag)
	}
	return nil
}

// dsnHost is host:port/dbname of a DSN, never its credentials.
func dsnHost(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return "?"
	}
	return u.Host + u.Path
}

// pgIdent quotes a postgres identifier.
func pgIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func lookPathDocker() (string, error) {
	p, err := exec.LookPath("docker")
	if err != nil {
		return "", errors.New("docker not found on PATH: the import runs pg_dump and psql in a postgres container of the server's major version (--plan needs no docker)")
	}
	return p, nil
}

func sortedValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, v+"_supabase_"+k)
	}
	sort.Strings(out)
	return out
}
