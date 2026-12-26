package supabaseimport

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/sqllex"
)

// managedRefRE matches a reference to an object in a schema Supabase runs
// and forge does not: auth.uid(), storage.foldername(), net.http_post(),
// cron.schedule(), vault.secrets. `extensions` is absent on purpose: the
// baseline recreates the portable extensions in a schema of that name.
var managedRefRE = regexp.MustCompile(`(?i)\b(auth|storage|realtime|supabase_functions|vault|net|cron|graphql|graphql_public|pgsodium)\.[a-z_"]`)

var createSchemaRE = regexp.MustCompile(`(?i)^CREATE\s+SCHEMA\s+`)

// Change kinds, as the report groups them.
const (
	ChangePolicy        = "policy"           // CREATE POLICY: translated or listed in row access
	ChangeRLS           = "rls"              // ALTER TABLE … ENABLE/FORCE ROW LEVEL SECURITY
	ChangeAuthFK        = "auth-foreign-key" // a foreign key into auth.* or storage.*
	ChangeAuthDefault   = "auth-default"     // DEFAULT auth.uid() and the like
	ChangePublication   = "publication"      // the realtime publication
	ChangeManagedRef    = "managed-ref"      // any other statement naming a Supabase schema
	ChangeAuthRoutine   = "auth-routine"     // a function kept whose body names auth.*
	ChangeKeptReference = "needs-edit"       // a CREATE TABLE still naming a Supabase schema
)

// Change is one thing the schema translation dropped or rewrote.
type Change struct {
	Kind string `json:"kind"`
	// Object names what it touched ("public.todos", "todos_user_id_fkey").
	Object string `json:"object"`
	// Detail is the statement's first line, or what was rewritten.
	Detail string `json:"detail"`
	// Dropped is true when the statement left the baseline entirely.
	Dropped bool `json:"dropped"`
}

// SchemaResult is the translated baseline and what the translation did.
type SchemaResult struct {
	// SQL is the migration body (no header).
	SQL     string   `json:"-"`
	Changes []Change `json:"changes"`
	// Extensions are recreated in the `extensions` schema by the baseline.
	Extensions []string `json:"extensions"`
	// ExtensionsLeft are installed in the project, not carried (Supabase's
	// own, or not available on a stock postgres): name → why.
	ExtensionsLeft map[string]string `json:"extensions_left,omitempty"`
}

// portableExtensions are contrib extensions a stock postgres ships, with the
// names a schema that uses one is likely to mention.
var portableExtensions = map[string]*regexp.Regexp{
	"uuid-ossp":     regexp.MustCompile(`\buuid_generate_v[1345]|\buuid_nil\b|\buuid_ns_`),
	"pgcrypto":      regexp.MustCompile(`\b(gen_salt|crypt|digest|hmac|gen_random_bytes|pgp_sym_encrypt|pgp_sym_decrypt|pgp_pub_encrypt|pgp_pub_decrypt|armor|dearmor)\s*\(`),
	"pg_trgm":       regexp.MustCompile(`\b(gin_trgm_ops|gist_trgm_ops|similarity|word_similarity|show_trgm)\b`),
	"citext":        regexp.MustCompile(`\bcitext\b`),
	"hstore":        regexp.MustCompile(`\bhstore\b`),
	"ltree":         regexp.MustCompile(`\bltree\b|\blquery\b`),
	"unaccent":      regexp.MustCompile(`\bunaccent\b`),
	"fuzzystrmatch": regexp.MustCompile(`\b(levenshtein|soundex|metaphone|dmetaphone|difference)\s*\(`),
	"btree_gin":     regexp.MustCompile(`USING gin \([^)]*\b(int[248]|text|uuid|timestamptz?|date)_ops\b`),
	"btree_gist":    regexp.MustCompile(`USING gist \([^)]*\b(int[248]|text|uuid|timestamptz?|date)_ops\b|EXCLUDE USING gist`),
	"intarray":      regexp.MustCompile(`\bgin__int_ops\b|\bgist__int_ops\b`),
	"cube":          regexp.MustCompile(`\bcube\b`),
	"earthdistance": regexp.MustCompile(`\bearth_distance\b|\bll_to_earth\b`),
	"tablefunc":     regexp.MustCompile(`\bcrosstab\s*\(`),
	"vector":        regexp.MustCompile(`\bvector\s*\(|\bvector_(cosine|l2|ip)_ops\b|\bhalfvec\b`),
	"postgis":       regexp.MustCompile(`\bgeometry\b|\bgeography\b`),
}

// stockMissing are portable-looking extensions a stock postgres image does
// NOT ship: the target must provide them.
var stockMissing = map[string]bool{"vector": true, "postgis": true}

// supabaseOwnExtensions are extensions that exist for Supabase's own services.
var supabaseOwnExtensions = map[string]string{
	"plpgsql":            "built in",
	"pg_graphql":         "Supabase's GraphQL API; forge serves Connect RPC",
	"pg_net":             "Supabase's async HTTP from SQL; call out from a forge worker instead",
	"pg_cron":            "Supabase's scheduler; see the cron jobs in this report",
	"pgsodium":           "Supabase Vault's encryption; store secrets with forge secret",
	"supabase_vault":     "Supabase Vault; store secrets with forge secret",
	"pgjwt":              "JWT signing in SQL; forge's identity issues tokens",
	"pg_stat_statements": "needs shared_preload_libraries; forge obs reads query timings",
	"pgaudit":            "server configuration, not schema",
	"pg_tle":             "Supabase's trusted-language extensions",
	"wrappers":           "Supabase Wrappers (foreign data)",
	"http":               "HTTP from SQL; call out from a forge worker instead",
	"index_advisor":      "Supabase's dashboard advisor",
	"hypopg":             "Supabase's dashboard advisor",
}

// TranslateSchema turns the project's schema, as pg_dump wrote it and with
// pg_dump's session prelude already stripped, into a baseline forge's
// migrator can apply to a postgres that has none of Supabase's schemas.
//
// It drops every statement whose meaning lives in a Supabase service (RLS
// policies and switches, foreign keys into auth.users, the realtime
// publication, views over auth.*), strips `DEFAULT auth.uid()` from columns,
// and recreates the extensions the schema uses in an `extensions` schema of
// its own, where pg_dump's qualified names expect them. Everything dropped is
// returned, so nothing leaves silently.
func TranslateSchema(dump string, cat *Catalog) SchemaResult {
	res := SchemaResult{ExtensionsLeft: map[string]string{}}
	var out strings.Builder
	prev := 0
	for _, st := range sqllex.Split(dump) {
		segEnd := st.End
		if segEnd < len(dump) && dump[segEnd] == ';' {
			segEnd++
		}
		seg := dump[prev:segEnd]
		lead := dump[prev:st.Start]
		text := dump[st.Start:st.End]
		prev = segEnd

		kept, changes := translateStatement(text, st.Words)
		res.Changes = append(res.Changes, changes...)
		switch {
		case kept == "":
			// Dropped with its leading pg_dump comment.
		case kept == text:
			out.WriteString(seg)
		default:
			out.WriteString(lead)
			out.WriteString(kept)
			out.WriteString(";")
		}
	}
	out.WriteString(dump[prev:])
	body := out.String()

	prelude := extensionPrelude(cat, body, &res)
	res.SQL = prelude + body
	return res
}

// translateStatement returns the statement as the baseline keeps it ("" when
// it is dropped) and what changed.
func translateStatement(text string, words []string) (string, []Change) {
	code := codeOnly(text)
	first := firstLine(text)
	has := func(seq ...string) bool { return hasWords(words, seq...) }
	switch {
	case has("create", "policy"):
		return "", []Change{{Kind: ChangePolicy, Object: policyTarget(words), Detail: first, Dropped: true}}
	case has("alter", "table") && (containsSeq(words, "row", "level", "security")):
		return "", []Change{{Kind: ChangeRLS, Object: alterTarget(words), Detail: first, Dropped: true}}
	case has("create", "publication") || has("alter", "publication"):
		return "", []Change{{Kind: ChangePublication, Object: alterTarget(words), Detail: first, Dropped: true}}
	case has("create", "schema") && !has("create", "schema", "if"):
		// pg_dump --schema=public writes CREATE SCHEMA public, which every
		// fresh database already has.
		return createSchemaRE.ReplaceAllString(text, "CREATE SCHEMA IF NOT EXISTS "), nil
	case has("comment", "on", "schema", "public") && strings.Contains(text, "'standard public schema'"):
		// postgres's own comment on a schema the migrating role may not own.
		return "", nil
	}
	if !managedRefRE.MatchString(code) {
		if routineHeader(words) && managedRefRE.MatchString(text) {
			// Kept: a function body is not resolved until it runs. It is
			// reported, because calling it fails without Supabase's schemas.
			return text, []Change{{Kind: ChangeAuthRoutine, Object: routineName(text), Detail: first}}
		}
		return text, nil
	}
	switch {
	case has("alter", "table") && containsSeq(words, "foreign", "key"):
		return "", []Change{{Kind: ChangeAuthFK, Object: constraintName(words), Detail: oneLine(text), Dropped: true}}
	case has("create", "table"):
		kept, stripped := stripManagedDefaults(text)
		var changes []Change
		for _, s := range stripped {
			changes = append(changes, Change{Kind: ChangeAuthDefault, Object: createTarget(words), Detail: s})
		}
		if managedRefRE.MatchString(codeOnly(kept)) {
			changes = append(changes, Change{Kind: ChangeKeptReference, Object: createTarget(words), Detail: "still names a Supabase schema (a CHECK or a generated column): edit the baseline by hand"})
		}
		return kept, changes
	case has("alter", "table") && containsSeq(words, "set", "default"):
		return "", []Change{{Kind: ChangeAuthDefault, Object: alterTarget(words), Detail: oneLine(text), Dropped: true}}
	}
	return "", []Change{{Kind: ChangeManagedRef, Object: objectOf(words), Detail: first, Dropped: true}}
}

// stripManagedDefaults removes, line by line, a column DEFAULT that names a
// Supabase schema (`user_id uuid DEFAULT auth.uid() NOT NULL,`). pg_dump
// writes one column per line, its DEFAULT before NOT NULL.
func stripManagedDefaults(text string) (string, []string) {
	lines := strings.Split(text, "\n")
	var stripped []string
	for i, l := range lines {
		if !managedRefRE.MatchString(codeOnly(l)) {
			continue
		}
		at := strings.Index(l, " DEFAULT ")
		if at < 0 {
			continue
		}
		rest := l[at:]
		end := len(rest)
		if nn := strings.Index(rest, " NOT NULL"); nn >= 0 {
			end = nn
		} else if strings.HasSuffix(rest, ",") {
			end = len(rest) - 1
		}
		def := rest[:end]
		if !managedRefRE.MatchString(def) {
			continue
		}
		lines[i] = l[:at] + rest[end:]
		col := strings.Fields(strings.TrimSpace(l))
		name := ""
		if len(col) > 0 {
			name = col[0]
		}
		stripped = append(stripped, name+strings.TrimRight(def, " "))
	}
	return strings.Join(lines, "\n"), stripped
}

// extensionPrelude creates the `extensions` schema and the portable
// extensions the schema uses there, and records the rest as left behind.
func extensionPrelude(cat *Catalog, body string, res *SchemaResult) string {
	if cat == nil {
		return ""
	}
	code := codeOnly(body)
	var create []string
	for _, e := range cat.Extensions {
		if why, own := supabaseOwnExtensions[e.Name]; own {
			if e.Name != "plpgsql" {
				res.ExtensionsLeft[e.Name] = why
			}
			continue
		}
		if e.Schema != "extensions" {
			// Installed in one of the project's own schemas: pg_dump wrote its
			// CREATE EXTENSION into the dump already.
			continue
		}
		re, portable := portableExtensions[e.Name]
		switch {
		case !portable:
			res.ExtensionsLeft[e.Name] = "installed in Supabase, not a stock contrib extension: add CREATE EXTENSION to a migration if the schema uses it and the target postgres has it"
		case re.MatchString(code):
			create = append(create, e.Name)
			if stockMissing[e.Name] {
				res.ExtensionsLeft[e.Name] = "carried, but a stock postgres image does not ship it: the target database must provide it"
			}
		}
	}
	sort.Strings(create)
	res.Extensions = create
	if len(create) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("-- Supabase installs extensions in a schema named `extensions`, and pg_dump\n")
	b.WriteString("-- qualifies their names with it (extensions.uuid_generate_v4()).\n")
	b.WriteString("CREATE SCHEMA IF NOT EXISTS extensions;\n")
	for _, e := range create {
		fmt.Fprintf(&b, "CREATE EXTENSION IF NOT EXISTS %s WITH SCHEMA extensions;\n", quoteIdent(e))
	}
	b.WriteString("\n")
	return b.String()
}

// codeOnly blanks the contents of string constants, dollar-quoted bodies and
// comments, so a reference inside them is never read as code. Offsets and
// newlines are preserved.
func codeOnly(s string) string {
	b := []byte(s)
	blank := func(i, j int) {
		for k := i; k < j && k < len(b); k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				j = len(s) - i
			}
			blank(i, i+j)
			i += j
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := sqllex.BlockCommentEnd(s, i)
			blank(i, j)
			i = j
		case c == '\'' || ((c == 'E' || c == 'e') && i+1 < len(s) && s[i+1] == '\'' && !sqllex.IdentBefore(s, i)):
			q, esc := i, c != '\''
			if esc {
				q = i + 1
			}
			j := sqllex.QuotedEnd(s, q, '\'', esc)
			blank(q+1, j-1)
			i = j
		case c == '"':
			i = sqllex.QuotedEnd(s, i, '"', false)
		case c == '$' && !sqllex.IdentBefore(s, i):
			j := sqllex.DollarQuoteEnd(s, i)
			if j > i+1 {
				blank(i, j)
			}
			i = j
		default:
			i++
		}
	}
	return string(b)
}

func hasWords(words []string, seq ...string) bool {
	if len(words) < len(seq) {
		return false
	}
	for i, w := range seq {
		if words[i] != w {
			return false
		}
	}
	return true
}

func containsSeq(words []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(words); i++ {
		if hasWords(words[i:], seq...) {
			return true
		}
	}
	return false
}

// routineHeader: CREATE [OR REPLACE] FUNCTION|PROCEDURE.
func routineHeader(words []string) bool {
	return hasWords(words, "create", "function") || hasWords(words, "create", "procedure") ||
		hasWords(words, "create", "or", "replace", "function") || hasWords(words, "create", "or", "replace", "procedure")
}

var routineNameRE = regexp.MustCompile(`(?is)^CREATE\s+(?:OR\s+REPLACE\s+)?(?:FUNCTION|PROCEDURE)\s+([^\s(]+)`)

func routineName(text string) string {
	if m := routineNameRE.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// policyTarget is the table a CREATE POLICY is on: the words after ON.
func policyTarget(words []string) string { return qualifiedAfter(words, "on") }

// alterTarget is the table of ALTER TABLE [ONLY] [IF EXISTS] x.
func alterTarget(words []string) string {
	i := 2
	for i < len(words) && (words[i] == "only" || words[i] == "if" || words[i] == "exists") {
		i++
	}
	return joinQualified(words, i)
}

func createTarget(words []string) string {
	i := 2
	for i < len(words) && (words[i] == "if" || words[i] == "not" || words[i] == "exists") {
		i++
	}
	return joinQualified(words, i)
}

func constraintName(words []string) string { return qualifiedAfter(words, "constraint") }

// objectOf names a statement's object: CREATE [OR REPLACE] [MATERIALIZED] VIEW x, etc.
func objectOf(words []string) string {
	for i, w := range words {
		switch w {
		case "view", "trigger", "index", "table", "function", "type", "sequence", "on":
			if i+1 < len(words) {
				return joinQualified(words, i+1)
			}
		}
	}
	return strings.Join(words[:min(3, len(words))], " ")
}

func qualifiedAfter(words []string, key string) string {
	for i, w := range words {
		if w == key && i+1 < len(words) {
			return joinQualified(words, i+1)
		}
	}
	return ""
}

// joinQualified reads schema.name from words at i: sqllex drops the dot, so
// a qualified name is two consecutive words. It cannot tell `public.todos`
// from `todos ENABLE`, so it joins only known schema words.
func joinQualified(words []string, i int) string {
	if i >= len(words) {
		return ""
	}
	if i+1 < len(words) && looksLikeSchema(words[i]) {
		return strings.Trim(words[i], `"`) + "." + strings.Trim(words[i+1], `"`)
	}
	return strings.Trim(words[i], `"`)
}

// schemaWords are the schemas joinQualified recognises; the CLI adds the
// project's own (SetProjectSchemas).
var schemaWords = map[string]bool{"public": true, "auth": true, "storage": true}

// SetProjectSchemas tells name parsing which words are the project's schemas.
func SetProjectSchemas(schemas []string) {
	for _, s := range schemas {
		schemaWords[strings.ToLower(s)] = true
	}
}

func looksLikeSchema(w string) bool { return schemaWords[strings.Trim(w, `"`)] }

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// oneLine collapses a statement's whitespace onto one line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
