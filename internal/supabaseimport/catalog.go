// Package supabaseimport reads a Supabase project and plans its move into a
// forge project: the schema and data of its own schemas, its Auth users, its
// Storage buckets and objects, its Row Level Security policies and its Edge
// Functions. `forge project import supabase` (internal/cli) drives it.
//
// WHAT IS READ, AND HOW. Everything comes from the project's Postgres, read
// only: Supabase keeps Auth in the `auth` schema, Storage's metadata in
// `storage`, policies in pg_policies. Rows of `auth.*` and `storage.*` are read
// as `to_jsonb(row)` so a GoTrue or Storage release that adds or drops a
// column changes what is present, never whether the query runs. Object bytes
// come from the Storage API (storage.go), the one place the service-role key
// is needed.
//
// WHAT IS WRITTEN is decided by pure functions over the catalog (schema.go,
// rowaccess.go, users.go, storage.go, functions.go), so each translation is
// tested without a database and the plan a user reads is exactly what the
// write does.
package supabaseimport

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// ManagedSchemas are the schemas Supabase owns: its services' state, its
// extensions' homes and its own bookkeeping. They are never dumped into the
// baseline; what of them matters (users, buckets, objects) moves through its
// own path.
var ManagedSchemas = []string{
	"auth", "storage", "realtime", "_realtime", "supabase_functions",
	"supabase_migrations", "extensions", "graphql", "graphql_public", "vault",
	"pgsodium", "pgsodium_masks", "net", "cron", "_analytics", "pgbouncer",
	"_supavisor", "pgtle", "information_schema",
}

// Catalog is what the import reads from a Supabase project's database.
type Catalog struct {
	// ServerMajor is the Postgres major version (pg_dump runs in that image).
	ServerMajor int
	// Schemas are the project's own schemas, the ones the baseline holds.
	Schemas []string
	Tables  []Table
	// Policies are the RLS policies on the project's own tables.
	Policies []Policy
	// StoragePolicies are the policies on storage.objects and storage.buckets.
	StoragePolicies []Policy
	ForeignKeys     []ForeignKey
	Extensions      []Extension
	// AuthRoutines are functions in the project's schemas whose source names
	// auth.* or storage.*: they survive the import but fail when called.
	AuthRoutines []Routine
	// AuthTriggers are triggers on auth.* or storage.* tables (the usual
	// "create a profile on sign-up" trigger): nothing fires them after the move.
	AuthTriggers []Trigger
	Users        []AuthUser
	Identities   []AuthIdentity
	// MFAFactors counts auth.mfa_factors rows; factors are not carried over.
	MFAFactors int
	Buckets    []Bucket
	Objects    []Object
	CronJobs   []CronJob
	// RealtimeTables are the tables in the supabase_realtime publication.
	RealtimeTables []string
}

// Table is one table of the project's own schemas.
type Table struct {
	Schema, Name string
	// RLS is relrowsecurity: row level security is enabled.
	RLS bool
	// ForceRLS is relforcerowsecurity.
	ForceRLS bool
	Comment  string
	Rows     int64
}

// QualifiedName is schema.name.
func (t Table) QualifiedName() string { return t.Schema + "." + t.Name }

// Policy is one row of pg_policies.
type Policy struct {
	Schema, Table, Name string
	Permissive          bool
	Roles               []string
	// Command is ALL, SELECT, INSERT, UPDATE or DELETE.
	Command string
	// Using and WithCheck are postgres's deparsed expressions ("" when absent).
	Using, WithCheck string
}

// ForeignKey is a single-column foreign key (the only kind an owner path can
// hop through). Multi-column keys are read with Columns > 1 and never hop.
type ForeignKey struct {
	Schema, Table, Name string
	Columns             []string
	RefSchema, RefTable string
	RefColumns          []string
}

// Extension is an installed extension and the schema it lives in.
type Extension struct {
	Name, Schema string
}

// Routine is a function whose body names a Supabase-managed schema.
type Routine struct {
	Schema, Name    string
	SecurityDefiner bool
	// Names are the managed schemas it names ("auth", "storage").
	Names []string
}

// Trigger is a trigger on a Supabase-managed table.
type Trigger struct {
	Table, Name, Definition string
}

// AuthUser is one auth.users row, as far as the import reads it.
type AuthUser struct {
	ID                string          `json:"id"`
	Email             *string         `json:"email"`
	Phone             *string         `json:"phone"`
	EncryptedPassword *string         `json:"encrypted_password"`
	EmailConfirmedAt  *string         `json:"email_confirmed_at"`
	BannedUntil       *string         `json:"banned_until"`
	DeletedAt         *string         `json:"deleted_at"`
	IsSSOUser         bool            `json:"is_sso_user"`
	IsAnonymous       bool            `json:"is_anonymous"`
	UserMetadata      json.RawMessage `json:"raw_user_meta_data"`
	AppMetadata       json.RawMessage `json:"raw_app_meta_data"`
	// Banned is computed by the query: banned_until is in the future.
	Banned bool `json:"-"`
}

// AuthIdentity is one auth.identities row.
type AuthIdentity struct {
	UserID   string `json:"user_id"`
	Provider string `json:"provider"`
	// ProviderID is the provider's stable user id (GoTrue >= 2.103 column
	// provider_id; older releases kept it in id and identity_data.sub).
	ProviderID   string          `json:"provider_id"`
	LegacyID     string          `json:"id"`
	IdentityData json.RawMessage `json:"identity_data"`
}

// Bucket is one storage.buckets row.
type Bucket struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Public           bool     `json:"public"`
	FileSizeLimit    *int64   `json:"file_size_limit"`
	AllowedMimeTypes []string `json:"allowed_mime_types"`
}

// Object is one storage.objects row.
type Object struct {
	Bucket      string
	Name        string
	Size        int64
	ContentType string
}

// CronJob is one cron.job row.
type CronJob struct {
	Name, Schedule, Command string
}

// ReadCatalog reads a Supabase project's database. It only reads.
func ReadCatalog(ctx context.Context, db queryer) (*Catalog, error) {
	c := &Catalog{}
	var num int
	if err := db.QueryRowContext(ctx, "SELECT current_setting('server_version_num')::int").Scan(&num); err != nil {
		return nil, fmt.Errorf("read the server version: %w", err)
	}
	c.ServerMajor = num / 10000

	var hasAuth bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('auth.users') IS NOT NULL").Scan(&hasAuth); err != nil {
		return nil, fmt.Errorf("look for auth.users: %w", err)
	}
	if !hasAuth {
		return nil, fmt.Errorf("the database has no auth.users: it is not a Supabase project's database (point --db-url at the project's Postgres: Project Settings → Database → Connection string, session mode)")
	}

	steps := []struct {
		what string
		read func(context.Context, queryer) error
	}{
		{"schemas", c.readSchemas},
		{"tables", c.readTables},
		{"policies", c.readPolicies},
		{"foreign keys", c.readForeignKeys},
		{"extensions", c.readExtensions},
		{"functions", c.readRoutines},
		{"triggers", c.readTriggers},
		{"auth users", c.readUsers},
		{"auth identities", c.readIdentities},
		{"mfa factors", c.readMFA},
		{"storage buckets", c.readBuckets},
		{"storage objects", c.readObjects},
		{"cron jobs", c.readCron},
		{"realtime publication", c.readRealtime},
	}
	for _, s := range steps {
		if err := s.read(ctx, db); err != nil {
			return nil, fmt.Errorf("read %s: %w", s.what, err)
		}
	}
	return c, nil
}

// managedSchemaSQL is the SQL array literal of ManagedSchemas.
func managedSchemaSQL() string {
	quoted := make([]string, len(ManagedSchemas))
	for i, s := range ManagedSchemas {
		quoted[i] = "'" + s + "'"
	}
	return "ARRAY[" + strings.Join(quoted, ",") + "]::text[]"
}

// ownSchemaFilter is a WHERE fragment over a schema-name column: the
// project's own schemas, never a managed or a system one.
func ownSchemaFilter(col string) string {
	return fmt.Sprintf("(%[1]s <> ALL(%[2]s) AND %[1]s NOT LIKE 'pg\\_%%' AND %[1]s <> 'information_schema')", col, managedSchemaSQL())
}

func (c *Catalog) readSchemas(ctx context.Context, db queryer) error {
	// A schema owned by a Supabase role that holds nothing of the project's
	// is still listed if it has a table; empty schemas are skipped.
	rows, err := db.QueryContext(ctx, `SELECT n.nspname FROM pg_namespace n
		WHERE `+ownSchemaFilter("n.nspname")+`
		  AND (n.nspname = 'public' OR EXISTS (SELECT 1 FROM pg_class c WHERE c.relnamespace = n.oid))
		ORDER BY n.nspname = 'public' DESC, n.nspname`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var s string
		if err := r.Scan(&s); err != nil {
			return err
		}
		c.Schemas = append(c.Schemas, s)
		return nil
	})
}

func (c *Catalog) readTables(ctx context.Context, db queryer) error {
	rows, err := db.QueryContext(ctx, `SELECT n.nspname, c.relname, c.relrowsecurity, c.relforcerowsecurity,
			coalesce(obj_description(c.oid, 'pg_class'), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND `+ownSchemaFilter("n.nspname")+`
		ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	if err := scanRows(rows, func(r *sql.Rows) error {
		var t Table
		if err := r.Scan(&t.Schema, &t.Name, &t.RLS, &t.ForceRLS, &t.Comment); err != nil {
			return err
		}
		c.Tables = append(c.Tables, t)
		return nil
	}); err != nil {
		return err
	}
	for i := range c.Tables {
		t := &c.Tables[i]
		q := fmt.Sprintf("SELECT count(*) FROM %s.%s", quoteIdent(t.Schema), quoteIdent(t.Name))
		if err := db.QueryRowContext(ctx, q).Scan(&t.Rows); err != nil {
			return fmt.Errorf("count %s: %w", t.QualifiedName(), err)
		}
	}
	return nil
}

func (c *Catalog) readPolicies(ctx context.Context, db queryer) error {
	rows, err := db.QueryContext(ctx, `SELECT schemaname, tablename, policyname, permissive = 'PERMISSIVE',
			roles::text[], cmd, coalesce(qual, ''), coalesce(with_check, '')
		FROM pg_policies
		WHERE `+ownSchemaFilter("schemaname")+` OR (schemaname = 'storage' AND tablename IN ('objects', 'buckets'))
		ORDER BY schemaname, tablename, policyname`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var (
			p     Policy
			roles pgTextArray
		)
		if err := r.Scan(&p.Schema, &p.Table, &p.Name, &p.Permissive, &roles, &p.Command, &p.Using, &p.WithCheck); err != nil {
			return err
		}
		p.Roles = roles
		if p.Schema == "storage" {
			c.StoragePolicies = append(c.StoragePolicies, p)
		} else {
			c.Policies = append(c.Policies, p)
		}
		return nil
	})
}

func (c *Catalog) readForeignKeys(ctx context.Context, db queryer) error {
	rows, err := db.QueryContext(ctx, `SELECT sn.nspname, s.relname, con.conname,
			ARRAY(SELECT a.attname::text FROM unnest(con.conkey) WITH ORDINALITY k(n, i)
			      JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.n ORDER BY k.i),
			rn.nspname, r.relname,
			ARRAY(SELECT a.attname::text FROM unnest(con.confkey) WITH ORDINALITY k(n, i)
			      JOIN pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.n ORDER BY k.i)
		FROM pg_constraint con
		JOIN pg_class s ON s.oid = con.conrelid JOIN pg_namespace sn ON sn.oid = s.relnamespace
		JOIN pg_class r ON r.oid = con.confrelid JOIN pg_namespace rn ON rn.oid = r.relnamespace
		WHERE con.contype = 'f' AND `+ownSchemaFilter("sn.nspname")+`
		ORDER BY 1, 2, 3`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var (
			fk       ForeignKey
			cols, rc pgTextArray
		)
		if err := r.Scan(&fk.Schema, &fk.Table, &fk.Name, &cols, &fk.RefSchema, &fk.RefTable, &rc); err != nil {
			return err
		}
		fk.Columns, fk.RefColumns = cols, rc
		c.ForeignKeys = append(c.ForeignKeys, fk)
		return nil
	})
}

func (c *Catalog) readExtensions(ctx context.Context, db queryer) error {
	rows, err := db.QueryContext(ctx, `SELECT e.extname, n.nspname FROM pg_extension e
		JOIN pg_namespace n ON n.oid = e.extnamespace ORDER BY 1`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var e Extension
		if err := r.Scan(&e.Name, &e.Schema); err != nil {
			return err
		}
		c.Extensions = append(c.Extensions, e)
		return nil
	})
}

func (c *Catalog) readRoutines(ctx context.Context, db queryer) error {
	rows, err := db.QueryContext(ctx, `SELECT n.nspname, p.proname, p.prosecdef, p.prosrc
		FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		LEFT JOIN pg_depend d ON d.objid = p.oid AND d.deptype = 'e'
		WHERE d.objid IS NULL AND `+ownSchemaFilter("n.nspname")+`
		ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var (
			rt  Routine
			src string
		)
		if err := r.Scan(&rt.Schema, &rt.Name, &rt.SecurityDefiner, &src); err != nil {
			return err
		}
		if rt.Names = managedSchemaRefs(src); len(rt.Names) > 0 {
			c.AuthRoutines = append(c.AuthRoutines, rt)
		}
		return nil
	})
}

func (c *Catalog) readTriggers(ctx context.Context, db queryer) error {
	rows, err := db.QueryContext(ctx, `SELECT n.nspname || '.' || cl.relname, t.tgname, pg_get_triggerdef(t.oid)
		FROM pg_trigger t JOIN pg_class cl ON cl.oid = t.tgrelid JOIN pg_namespace n ON n.oid = cl.relnamespace
		WHERE NOT t.tgisinternal AND n.nspname IN ('auth', 'storage')
		  AND pg_get_triggerdef(t.oid) !~ 'EXECUTE FUNCTION (storage|auth)\.'
		ORDER BY 1, 2`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var tg Trigger
		if err := r.Scan(&tg.Table, &tg.Name, &tg.Definition); err != nil {
			return err
		}
		c.AuthTriggers = append(c.AuthTriggers, tg)
		return nil
	})
}

func (c *Catalog) readUsers(ctx context.Context, db queryer) error {
	rows, err := db.QueryContext(ctx, `SELECT to_jsonb(u), coalesce(u.banned_until > now(), false)
		FROM auth.users u ORDER BY u.created_at NULLS FIRST, u.id`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var (
			raw    []byte
			banned bool
		)
		if err := r.Scan(&raw, &banned); err != nil {
			return err
		}
		var u AuthUser
		if err := json.Unmarshal(raw, &u); err != nil {
			return fmt.Errorf("decode a user: %w", err)
		}
		u.Banned = banned
		c.Users = append(c.Users, u)
		return nil
	})
}

func (c *Catalog) readIdentities(ctx context.Context, db queryer) error {
	if ok, err := relationExists(ctx, db, "auth.identities"); err != nil || !ok {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT to_jsonb(i) FROM auth.identities i ORDER BY i.user_id, i.provider`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var raw []byte
		if err := r.Scan(&raw); err != nil {
			return err
		}
		var id AuthIdentity
		if err := json.Unmarshal(raw, &id); err != nil {
			return fmt.Errorf("decode an identity: %w", err)
		}
		c.Identities = append(c.Identities, id)
		return nil
	})
}

func (c *Catalog) readMFA(ctx context.Context, db queryer) error {
	if ok, err := relationExists(ctx, db, "auth.mfa_factors"); err != nil || !ok {
		return err
	}
	return db.QueryRowContext(ctx, "SELECT count(*) FROM auth.mfa_factors").Scan(&c.MFAFactors)
}

func (c *Catalog) readBuckets(ctx context.Context, db queryer) error {
	if ok, err := relationExists(ctx, db, "storage.buckets"); err != nil || !ok {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT to_jsonb(b) FROM storage.buckets b ORDER BY b.id`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var raw []byte
		if err := r.Scan(&raw); err != nil {
			return err
		}
		var b Bucket
		if err := json.Unmarshal(raw, &b); err != nil {
			return fmt.Errorf("decode a bucket: %w", err)
		}
		c.Buckets = append(c.Buckets, b)
		return nil
	})
}

// folderPlaceholder is the empty object Supabase's dashboard writes to show
// an empty folder; it is not content.
const folderPlaceholder = ".emptyFolderPlaceholder"

func (c *Catalog) readObjects(ctx context.Context, db queryer) error {
	if ok, err := relationExists(ctx, db, "storage.objects"); err != nil || !ok {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT bucket_id, name,
			coalesce((metadata->>'size')::bigint, 0), coalesce(metadata->>'mimetype', '')
		FROM storage.objects WHERE name IS NOT NULL ORDER BY bucket_id, name`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var o Object
		if err := r.Scan(&o.Bucket, &o.Name, &o.Size, &o.ContentType); err != nil {
			return err
		}
		if o.Name == folderPlaceholder || strings.HasSuffix(o.Name, "/"+folderPlaceholder) {
			return nil
		}
		c.Objects = append(c.Objects, o)
		return nil
	})
}

func (c *Catalog) readCron(ctx context.Context, db queryer) error {
	if ok, err := relationExists(ctx, db, "cron.job"); err != nil || !ok {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT coalesce(jobname, jobid::text), schedule, command FROM cron.job ORDER BY 1`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var j CronJob
		if err := r.Scan(&j.Name, &j.Schedule, &j.Command); err != nil {
			return err
		}
		c.CronJobs = append(c.CronJobs, j)
		return nil
	})
}

func (c *Catalog) readRealtime(ctx context.Context, db queryer) error {
	rows, err := db.QueryContext(ctx, `SELECT schemaname || '.' || tablename FROM pg_publication_tables
		WHERE pubname = 'supabase_realtime' ORDER BY 1`)
	if err != nil {
		return err
	}
	return scanRows(rows, func(r *sql.Rows) error {
		var t string
		if err := r.Scan(&t); err != nil {
			return err
		}
		c.RealtimeTables = append(c.RealtimeTables, t)
		return nil
	})
}

// Table returns the table schema.name, or nil.
func (c *Catalog) Table(schema, name string) *Table {
	for i := range c.Tables {
		if c.Tables[i].Schema == schema && c.Tables[i].Name == name {
			return &c.Tables[i]
		}
	}
	return nil
}

// TotalRows sums the row counts of the project's tables.
func (c *Catalog) TotalRows() int64 {
	var n int64
	for _, t := range c.Tables {
		n += t.Rows
	}
	return n
}

func relationExists(ctx context.Context, db queryer, name string) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&ok)
	return ok, err
}

func scanRows(rows *sql.Rows, each func(*sql.Rows) error) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := each(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// quoteIdent quotes a postgres identifier.
func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// pgTextArray scans a postgres text[] in its text form ({a,b,"c d"}).
type pgTextArray []string

func (a *pgTextArray) Scan(src any) error {
	var s string
	switch v := src.(type) {
	case nil:
		*a = nil
		return nil
	case string:
		s = v
	case []byte:
		s = string(v)
	default:
		return fmt.Errorf("pgTextArray: cannot scan %T", src)
	}
	*a = parsePGArray(s)
	return nil
}

// parsePGArray reads a one-dimensional postgres array literal.
func parsePGArray(s string) []string {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil
	}
	s = s[1 : len(s)-1]
	var (
		out    []string
		cur    strings.Builder
		quoted bool
		inQ    bool
	)
	flush := func() {
		v := cur.String()
		if !quoted && v == "NULL" {
			v = ""
		}
		out = append(out, v)
		cur.Reset()
		quoted = false
	}
	if s == "" {
		return []string{}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case inQ && ch == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case ch == '"':
			inQ = !inQ
			quoted = true
		case !inQ && ch == ',':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return out
}

// managedSchemaRefs returns, sorted, the Supabase-managed schemas whose
// objects src names as `<schema>.` (auth.uid(), storage.objects, net.http_post).
func managedSchemaRefs(src string) []string {
	seen := map[string]bool{}
	for _, m := range managedRefRE.FindAllStringSubmatch(src, -1) {
		seen[strings.ToLower(m[1])] = true
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
