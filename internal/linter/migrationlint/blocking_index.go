package migrationlint

import (
	"fmt"
	"regexp"
	"strings"
)

// A PLAIN CREATE INDEX ON A TABLE THAT ALREADY EXISTS BLOCKS ITS WRITES.
//
// CREATE INDEX without CONCURRENTLY holds a SHARE lock on the table for the
// whole build: reads go on, but every INSERT, UPDATE and DELETE waits until
// the index is built, which on a populated table is the length of a full
// scan and sort. `forge db analyze` measures it (db-analyze-blocking-index-
// build) against a real postgres; this rule is its static twin, so `forge
// lint --migration-safety` names the shape before anything runs (NS FG-35).
//
// Static analysis cannot know a table's size, so the finding is a WARNING at
// any pin: an index on a table that is still empty in every environment is
// fine as written. The one emptiness it can prove is local: a table this
// file creates with a plain CREATE TABLE, indexed before any statement that
// could put a row in it. Only recognized harmless DDL may come between;
// unknown statements, including CREATE forms that can execute SQL or expose
// existing rows, end the proof and the index is reported. lint.rules raises the rule to an error
// for a project that wants it to gate.
//
// CREATE TABLE IF NOT EXISTS proves less: the table may pre-exist with rows,
// so a plain CREATE INDEX on it is still reported. A CREATE INDEX IF NOT
// EXISTS on it, though, is the re-runnable shape migratekit's
// MissingMigrationError recommends, and it is safe either way the file runs:
// wherever the table is new, the index is built on an empty table; wherever
// it pre-exists from an earlier run of the same file (one file is one
// transaction, so that run created both), the index exists too and the
// statement is a no-op.

// RuleBlockingIndexBuild is the rule ID for a non-concurrent CREATE INDEX on a
// table this migration did not create.
const RuleBlockingIndexBuild = "blocking-index-build"

// BlockingIndexBuildRemediation is the fix text for a blocking-index-build
// finding.
const BlockingIndexBuildRemediation = "build the index with CREATE INDEX CONCURRENTLY, alone in a migration file of its own (`forge db migration new <name>`; postgres refuses CONCURRENTLY inside a transaction block, and a lone statement runs outside one). If the table is empty in every environment, the plain build is fine: `forge db analyze` measures it against a real postgres"

const (
	indexIdentifierPattern = `(?:"(?:[^"]|"")+"|[a-zA-Z_][\w$]*)`
	indexRelationPattern   = `(?:` + indexIdentifierPattern + `\s*\.\s*)?` + indexIdentifierPattern
)

var (
	// Groups: 1 CONCURRENTLY, 2 IF NOT EXISTS, 3 the table.
	createIndexRe = regexp.MustCompile(`(?is)^\s*create\s+(?:unique\s+)?index\s+(concurrently\s+)?(if\s+not\s+exists\s+)?(?:(?:"[^"]+"|[a-zA-Z_][\w$]*)\s+)?on\s+(?:only\s+)?(` + indexRelationPattern + `)\s*(?:\(|using\b)`)
	// The first token after the table name must open a column list. This
	// excludes PARTITION OF, OF <type> and column-list-free CTAS. The AS
	// check also excludes CTAS with column names before AS <query>.
	// Groups: 1 IF NOT EXISTS, 2 the table.
	createTableRe = regexp.MustCompile(`(?is)^\s*create\s+(?:(?:global\s+|local\s+)?(?:temporary|temp|unlogged)\s+)?table\s+(if\s+not\s+exists\s+)?(` + indexRelationPattern + `)\s*\(`)
	ctasRe        = regexp.MustCompile(`(?is)\bas\s*\(?\s*(?:select|with|values|table|execute)\b`)
	// Preserve only a bare nullable column of a known built-in type. A
	// default, generated expression, constraint, or unknown type is not a
	// proof: it can execute SQL, even in an otherwise plain ADD COLUMN.
	addOneColumnRe = regexp.MustCompile(`(?is)^\s*alter\s+table\s+(?:only\s+)?(` + indexRelationPattern + `)\s+add\s+column\s+` + indexIdentifierPattern + `\s+(?:text|smallint|integer|int|bigint|boolean|bool|uuid|bytea)\s*$`)
	// A named foreign key on a table: what forge's entity scaffold writes
	// between a CREATE TABLE and its indexes (`ALTER TABLE tasks ADD
	// CONSTRAINT tasks_project_id_fkey FOREIGN KEY (project_id) REFERENCES
	// projects (id);`). Validating it over an empty table reads no rows and
	// writes none, and it runs no user SQL (unlike a CHECK, which may call a
	// function). Only plain column lists and the standard referential
	// clauses are accepted. Group 1 is the table.
	addForeignKeyRe = regexp.MustCompile(`(?is)^\s*alter\s+table\s+(?:only\s+)?(` + indexRelationPattern + `)\s+add\s+constraint\s+` + indexIdentifierPattern +
		`\s+foreign\s+key\s*\([^()]*\)\s*references\s+` + indexRelationPattern + `\s*(?:\([^()]*\))?` +
		`(?:\s*(?:match\s+(?:full|simple|partial)|on\s+(?:delete|update)\s+(?:cascade|restrict|no\s+action|set\s+null|set\s+default)(?:\s*\([^()]*\))?|not\s+deferrable|deferrable|initially\s+(?:deferred|immediate)|not\s+valid))*\s*$`)
	// CREATE SEQUENCE and ALTER SEQUENCE: a table with a sequence-backed
	// column is born as CREATE SEQUENCE s; CREATE TABLE t (… DEFAULT
	// nextval('s')); ALTER SEQUENCE s OWNED BY t.c (obs 7ec73da7). Neither
	// statement reads or writes a table row, and every option either takes
	// is a constant (AS accepts only smallint, integer or bigint), so neither
	// can run user SQL.
	sequenceDDLRe = regexp.MustCompile(`(?is)^\s*(?:create\s+(?:(?:temporary|temp|unlogged)\s+)?sequence|alter\s+sequence)\s`)
	// A plain (not MATERIALIZED) view: postgres stores the query and runs
	// none of it, so no row of any table is read or written. pg_dump writes
	// views between the CREATE TABLEs and the constraints that follow them.
	createViewRe = regexp.MustCompile(`(?is)^\s*create\s+(?:or\s+replace\s+)?(?:(?:temporary|temp)\s+)?(?:recursive\s+)?view\s`)
	// The serial default pg_dump writes after a table (`ALTER TABLE ONLY t
	// ALTER COLUMN id SET DEFAULT nextval('t_id_seq'::regclass)`). A default
	// is evaluated only for rows inserted later, never over existing ones,
	// and nextval of a regclass literal is the only expression accepted.
	// Group 1 is the table.
	setSerialDefaultRe = regexp.MustCompile(`(?is)^\s*alter\s+table\s+(?:only\s+)?(` + indexRelationPattern + `)\s+alter\s+column\s+` + indexIdentifierPattern +
		`\s+set\s+default\s+nextval\s*\(\s*'[^']*'(?:\s*::\s*regclass)?\s*\)\s*$`)
	// An identity added to a column (`ALTER TABLE t ALTER COLUMN id ADD
	// GENERATED ALWAYS AS IDENTITY (SEQUENCE NAME s START WITH 1 …)`, what
	// pg_dump writes for an identity column): it creates the sequence and
	// rewrites no row; its options are constants. Group 1 is the table.
	addIdentityRe = regexp.MustCompile(`(?is)^\s*alter\s+table\s+(?:only\s+)?(` + indexRelationPattern + `)\s+alter\s+column\s+` + indexIdentifierPattern +
		`\s+add\s+generated\s+(?:always|by\s+default)\s+as\s+identity\s*(?:\([^()]*\))?\s*$`)
	// A primary key or unique constraint over plain columns (pg_dump writes
	// every one as its own ALTER TABLE after the tables). On an empty table
	// the index it builds holds no entry, so no row is read and no operator
	// runs. Group 1 is the table.
	addKeyConstraintRe = regexp.MustCompile(`(?is)^\s*alter\s+table\s+(?:only\s+)?(` + indexRelationPattern + `)\s+add\s+constraint\s+` + indexIdentifierPattern +
		`\s+(?:primary\s+key|unique)\s*\([^()]*\)\s*$`)
)

// A differently qualified name is not proof of the same relation: without
// the live search path, t may refer to anything other than public.t.
// Keep the schema separate from the name so quoted dots do not alias it.
func relationKey(name string) indexRelation {
	inQuote := false
	for i, r := range name {
		if r == '"' {
			inQuote = !inQuote
		}
		if r == '.' && !inQuote {
			return indexRelation{indexIdentifierKey(name[:i]), indexIdentifierKey(name[i+1:])}
		}
	}
	return indexRelation{name: indexIdentifierKey(name)}
}

type indexRelation struct{ schema, name string }

func indexIdentifierKey(name string) string {
	name = strings.TrimSpace(name)
	if len(name) >= 2 && name[0] == '"' && name[len(name)-1] == '"' {
		return strings.ReplaceAll(name[1:len(name)-1], `""`, `"`)
	}
	return strings.ToLower(name)
}

// tableProof is what the file has proved about a table it created.
type tableProof int

const (
	// createdEmpty: a plain CREATE TABLE made it, so it is empty.
	createdEmpty tableProof = iota + 1
	// createdIfNotExists: a CREATE TABLE IF NOT EXISTS named it. It is empty
	// wherever the statement did real work; elsewhere it pre-existed, maybe
	// with rows, so only a CREATE INDEX IF NOT EXISTS on it is unreported.
	createdIfNotExists
)

// createdTable reports the table a statement creates EMPTY, and how sure the
// file can be of it: a plain CREATE TABLE is createdEmpty, a CREATE TABLE IF
// NOT EXISTS (a no-op over a table that may hold rows) is createdIfNotExists.
// Not CREATE TABLE … AS: it creates the table full.
func createdTable(stmt string) (indexRelation, tableProof, bool) {
	m := createTableRe.FindStringSubmatch(stmt)
	if len(m) < 3 || ctasRe.MatchString(stmt) {
		return indexRelation{}, 0, false
	}
	if m[1] != "" {
		return relationKey(m[2]), createdIfNotExists, true
	}
	return relationKey(m[2]), createdEmpty, true
}

// indexIsSafe reports whether a CREATE INDEX on table, IF NOT EXISTS or not,
// is not a blocking build given what the file proved about the table.
func indexIsSafe(proof tableProof, ifNotExists bool) bool {
	return proof == createdEmpty || (proof == createdIfNotExists && ifNotExists)
}

// preservesEmptyTables recognizes the small set of statements that leave a
// fresh-table proof intact: COMMENT, GRANT, REVOKE, sequence DDL, a bare
// nullable ADD COLUMN or a plain foreign key on a fresh table, and a CREATE
// INDEX the proof already covers. Unknown DDL is not harmless by default: for
// example CREATE EXTENSION runs SQL and ATTACH PARTITION can expose existing
// rows. An index on a relation not already known empty may evaluate arbitrary
// index expressions, so it does not preserve proofs for other tables either.
func preservesEmptyTables(stmt string, emptyTables map[indexRelation]tableProof) bool {
	head := strings.TrimSpace(stmt)
	if end := strings.IndexAny(head, " \t\r\n"); end >= 0 {
		head = head[:end]
	}
	if sequenceDDLRe.MatchString(stmt) {
		return true
	}
	switch strings.ToLower(head) {
	case "comment", "grant", "revoke":
		return true
	case "alter":
		// Only a table proved empty: validating a foreign key over a table
		// named IF NOT EXISTS (it may already hold rows) can run user-defined
		// equality operators, which may write to another fresh table.
		if m := addForeignKeyRe.FindStringSubmatch(stmt); len(m) >= 2 {
			return emptyTables[relationKey(m[1])] == createdEmpty
		}
		if m := setSerialDefaultRe.FindStringSubmatch(stmt); len(m) >= 2 {
			return emptyTables[relationKey(m[1])] == createdEmpty
		}
		if m := addIdentityRe.FindStringSubmatch(stmt); len(m) >= 2 {
			return emptyTables[relationKey(m[1])] == createdEmpty
		}
		if m := addKeyConstraintRe.FindStringSubmatch(stmt); len(m) >= 2 {
			return emptyTables[relationKey(m[1])] == createdEmpty
		}
		m := addOneColumnRe.FindStringSubmatch(stmt)
		return len(m) >= 2 && emptyTables[relationKey(m[1])] != 0
	case "create":
		if createViewRe.MatchString(stmt) {
			return true
		}
		m := createIndexRe.FindStringSubmatch(stmt)
		return len(m) >= 4 && indexIsSafe(emptyTables[relationKey(m[3])], m[2] != "")
	default:
		return false
	}
}

// blockingIndexFinding reports a plain CREATE INDEX on a table not in
// created, or not proved safe to index by it (indexIsSafe).
func blockingIndexFinding(file string, stmt statement, created map[indexRelation]tableProof) (Finding, bool) {
	m := createIndexRe.FindStringSubmatch(stmt.Text)
	if len(m) < 4 || m[1] != "" {
		return Finding{}, false
	}
	table := relationKey(m[3])
	if indexIsSafe(created[table], m[2] != "") {
		return Finding{}, false
	}
	why := "it is not a table this file created and has written nothing to"
	if created[table] == createdIfNotExists {
		why = "this file creates it only IF NOT EXISTS; CREATE INDEX IF NOT EXISTS on it is the re-runnable shape"
	}
	return Finding{
		File:     file,
		Line:     stmt.Line,
		Rule:     RuleBlockingIndexBuild,
		Severity: SeverityWarn,
		Message: fmt.Sprintf("CREATE INDEX on %s, which may already hold rows (%s), blocks every write to it for the whole build on a populated table; build it CONCURRENTLY in a migration file of its own",
			strings.TrimSpace(m[3]), why),
	}, true
}
