package supabaseimport

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Access is how a table's Row Level Security translates to forge.
type Access string

const (
	// AccessOwner means every policy is the same "the caller owns the row"
	// predicate, directly or through one foreign key. It becomes a declared
	// `forge:owner=` the generated CRUD enforces.
	AccessOwner Access = "owner"
	// AccessPublicRead means the only policies let everyone SELECT (USING true).
	// It becomes `forge:public`.
	AccessPublicRead Access = "public-read"
	// AccessDenyAll means RLS is on with no policy, so only the service role read
	// it. It stays unresolved: ownership lint must require intervention.
	AccessDenyAll Access = "deny-all"
	// AccessNoRLS means RLS is off. Supabase served it to every client its grants
	// allowed; forge leaves it unmarked, so `crud-table-unowned` asks.
	AccessNoRLS Access = "no-rls"
	// AccessHandPort means anything else. Its policies are listed verbatim and the
	// table is left unmarked, so the lint keeps asking until it is scoped.
	AccessHandPort Access = "hand-port"
)

// TableAccess is one table's translation.
type TableAccess struct {
	Table  string `json:"table"`
	Access Access `json:"access"`
	// Marker is the COMMENT ON TABLE marker the import writes ("" for none).
	Marker string `json:"marker,omitempty"`
	// Notes say what the marker does not carry (commands Supabase denied
	// clients, a predicate to port).
	Notes    []string `json:"notes,omitempty"`
	Policies []Policy `json:"policies,omitempty"`
}

var (
	// selectUIDRE is the `(select auth.uid())` form Supabase's advisor
	// recommends, as postgres deparses it.
	selectUIDRE = regexp.MustCompile(`\(\s*SELECT\s+auth\.uid\(\)\s+AS\s+uid\s*\)`)
	castRE      = regexp.MustCompile(`::(?:text|uuid|character varying)`)
	// simpleParenRE is a parenthesised bare name or call, which casts leave
	// behind: ((auth.uid())::text = (user_id)::text).
	simpleParenRE = regexp.MustCompile(`\(([A-Za-z_][A-Za-z0-9_.]*(?:\(\))?)\)`)
	identRE       = `"?([A-Za-z_][A-Za-z0-9_]*)"?`
	ownerEqRE     = regexp.MustCompile(`^(?:auth\.uid\(\)\s*=\s*` + identRE + `|` + identRE + `\s*=\s*auth\.uid\(\))$`)
	// existsRE is postgres's deparse of a one-hop ownership check:
	// EXISTS ( SELECT 1 FROM projects p WHERE ((p.id = tasks.project_id) AND (p.owner_id = auth.uid())))
	existsRE = regexp.MustCompile(`^EXISTS\s*\(\s*SELECT\s+1\s+FROM\s+(?:` + identRE + `\.)?` + identRE + `(?:\s+(?:AS\s+)?` + identRE + `)?\s+WHERE\s+(.*)\)$`)
)

// ownerPredicate reads a policy expression as "the caller owns the row" and
// returns the forge:owner path it means ("user_id", "project_id>owner_id"),
// or "" when it is anything else.
func ownerPredicate(expr string, table string, cat *Catalog, schema string) string {
	e := normalizeExpr(expr)
	if m := ownerEqRE.FindStringSubmatch(e); m != nil {
		return firstNonEmpty(m[1], m[2])
	}
	m := existsRE.FindStringSubmatch(e)
	if m == nil {
		return ""
	}
	parentSchema, parent, alias, where := firstNonEmpty(m[1], schema), m[2], m[3], m[4]
	if alias == "" {
		alias = parent
	}
	conj := splitAnd(normalizeExpr(where))
	if len(conj) != 2 {
		return ""
	}
	var joinParent, joinChild, ownerCol string
	for _, c := range conj {
		c = normalizeExpr(c)
		if mm := ownerEqRE.FindStringSubmatch(c); mm != nil {
			col := firstNonEmpty(mm[1], mm[2])
			if a, b, ok := strings.Cut(col, "."); ok && a == alias {
				col = b
			}
			ownerCol = col
			continue
		}
		// owner column qualified with the alias: p.owner_id = auth.uid()
		if strings.HasPrefix(c, alias+".") && strings.HasSuffix(c, "= auth.uid()") {
			ownerCol = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(c, alias+"."), "= auth.uid()"))
			continue
		}
		if strings.HasPrefix(c, "auth.uid() = "+alias+".") {
			ownerCol = strings.TrimPrefix(c, "auth.uid() = "+alias+".")
			continue
		}
		l, r, ok := strings.Cut(c, " = ")
		if !ok {
			return ""
		}
		l, r = strings.TrimSpace(l), strings.TrimSpace(r)
		switch {
		case strings.HasPrefix(l, alias+".") && strings.HasPrefix(r, table+"."):
			joinParent, joinChild = strings.TrimPrefix(l, alias+"."), strings.TrimPrefix(r, table+".")
		case strings.HasPrefix(r, alias+".") && strings.HasPrefix(l, table+"."):
			joinParent, joinChild = strings.TrimPrefix(r, alias+"."), strings.TrimPrefix(l, table+".")
		default:
			return ""
		}
	}
	if joinParent == "" || ownerCol == "" || !validIdent(ownerCol) {
		return ""
	}
	// The hop must be a single-column foreign key from this table to the
	// parent's joined column: that is what forge:owner's `>` follows.
	for _, fk := range cat.ForeignKeys {
		if fk.Schema == schema && fk.Table == table && len(fk.Columns) == 1 && fk.Columns[0] == joinChild &&
			fk.RefSchema == parentSchema && fk.RefTable == parent && len(fk.RefColumns) == 1 && fk.RefColumns[0] == joinParent {
			if !parentVisibleToOwner(cat, parentSchema, parent, ownerCol) {
				return ""
			}
			return joinChild + ">" + ownerCol
		}
	}
	return ""
}

// parentVisibleToOwner proves the EXISTS subquery's SELECT RLS adds no
// restriction for rows matching its owner equality. Check each client role:
// permissive policies need to allow it and restrictive policies must not narrow
// it. Only literal true and direct owner equality are proved here; in particular,
// do not recurse through EXISTS policies (which may form cycles).
func parentVisibleToOwner(cat *Catalog, schema, table, ownerCol string) bool {
	parent := cat.Table(schema, table)
	if parent == nil {
		return false
	}
	if !parent.RLS {
		return true
	}
	for _, role := range []string{"anon", "authenticated"} {
		allowed := false
		for _, p := range cat.Policies {
			if p.Schema != schema || p.Table != table || (p.Command != "SELECT" && p.Command != "ALL") {
				continue
			}
			applies := false
			for _, r := range p.Roles {
				if !clientRoles[r] {
					return false // custom role membership is not known
				}
				applies = applies || r == "public" || r == role
			}
			if !applies {
				continue
			}
			e := normalizeExpr(firstNonEmpty(strings.TrimSpace(p.Using), "true"))
			if e != "true" {
				m := ownerEqRE.FindStringSubmatch(e)
				if len(m) != 3 || firstNonEmpty(m[1], m[2]) != ownerCol {
					return false
				}
			}
			allowed = allowed || p.Permissive
		}
		if !allowed {
			return false
		}
	}
	return true
}

var validIdentRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validIdent(s string) bool { return validIdentRE.MatchString(s) }

// normalizeExpr strips outer parentheses, casts and the `(SELECT auth.uid()
// AS uid)` wrapper, and collapses whitespace.
func normalizeExpr(e string) string {
	e = strings.Join(strings.Fields(e), " ")
	e = selectUIDRE.ReplaceAllString(e, "auth.uid()")
	e = castRE.ReplaceAllString(e, "")
	for {
		n := simpleParenRE.ReplaceAllString(e, "$1")
		if n == e {
			break
		}
		e = n
	}
	e = strings.ReplaceAll(e, "( ", "(")
	e = strings.ReplaceAll(e, " )", ")")
	for {
		t := strings.TrimSpace(e)
		if len(t) >= 2 && t[0] == '(' && t[len(t)-1] == ')' && balanced(t[1:len(t)-1]) {
			e = t[1 : len(t)-1]
			continue
		}
		return t
	}
}

// balanced reports whether s's parentheses balance and never close more
// than they opened (so "(a) AND (b)" is not unwrapped from "((a) AND (b))"
// wrongly).
func balanced(s string) bool {
	d := 0
	for _, c := range s {
		switch c {
		case '(':
			d++
		case ')':
			d--
			if d < 0 {
				return false
			}
		}
	}
	return d == 0
}

// splitAnd splits a top-level AND conjunction.
func splitAnd(e string) []string {
	var (
		out []string
		d   int
		at  int
	)
	for i := 0; i < len(e); i++ {
		switch e[i] {
		case '(':
			d++
		case ')':
			d--
		case ' ':
			if d == 0 && strings.HasPrefix(e[i:], " AND ") {
				out = append(out, e[at:i])
				at = i + 5
				i += 4
			}
		}
	}
	return append(out, e[at:])
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// clientRoles are the roles a Supabase client request runs as. A policy for
// any other role (service_role, a custom one) is not about clients.
var clientRoles = map[string]bool{"public": true, "anon": true, "authenticated": true}

// TranslateRowAccess classifies every table of the catalog.
func TranslateRowAccess(cat *Catalog) []TableAccess {
	byTable := map[string][]Policy{}
	for _, p := range cat.Policies {
		k := p.Schema + "." + p.Table
		byTable[k] = append(byTable[k], p)
	}
	out := make([]TableAccess, 0, len(cat.Tables))
	for _, t := range cat.Tables {
		out = append(out, classifyTable(t, byTable[t.QualifiedName()], cat))
	}
	return out
}

func classifyTable(t Table, ps []Policy, cat *Catalog) TableAccess {
	ta := TableAccess{Table: t.QualifiedName(), Policies: ps}
	if !t.RLS {
		ta.Access = AccessNoRLS
		ta.Notes = append(ta.Notes, "RLS was off: Supabase's REST API served this table to any client its grants allowed, the anon key included. Decide who may read and write it.")
		return ta
	}
	if len(ps) == 0 {
		ta.Access = AccessDenyAll
		ta.Notes = append(ta.Notes, "Unresolved: Supabase RLS denied every client (no policy). Do not expose client CRUD; implement an enforceable denial before serving this table. No scope exemption is emitted, so crud-table-unowned continues to require intervention.")
		return ta
	}

	owner := ""
	uniform := true
	publicRead := true
	readRoles := map[string]bool{}
	commandRoles := map[string]map[string]bool{}
	allowed := map[string]bool{}
	for _, p := range ps {
		allowed[p.Command] = true
		if !p.Permissive {
			uniform, publicRead = false, false
		}
		onlyClients := true
		for _, r := range p.Roles {
			if !clientRoles[r] {
				onlyClients = false
			}
		}
		if !onlyClients {
			uniform, publicRead = false, false
		}
		if p.Permissive && onlyClients {
			for _, command := range allowedCommands(map[string]bool{p.Command: true}) {
				if commandRoles[command] == nil {
					commandRoles[command] = map[string]bool{}
				}
				for _, role := range p.Roles {
					commandRoles[command][role] = true
				}
			}
		}
		predicates := effectivePredicates(p)
		if !(p.Command == "SELECT" && len(predicates) == 1 && normalizeExpr(predicates[0]) == "true") {
			publicRead = false
		} else if p.Permissive && onlyClients {
			for _, r := range p.Roles {
				readRoles[r] = true
			}
		}
		for _, e := range predicates {
			o := ownerPredicate(e, t.Name, cat, t.Schema)
			switch {
			case o == "":
				uniform = false
			case owner == "":
				owner = o
			case owner != o:
				uniform = false
			}
		}
	}
	// Recognized client roles are not necessarily all client roles. Combine
	// permissive SELECT policies, but require visibility for both signed-out
	// and signed-in callers before declaring the table public.
	if publicRead && !readRoles["public"] && !(readRoles["anon"] && readRoles["authenticated"]) {
		publicRead = false
		var admitted []string
		for _, role := range []string{"anon", "authenticated"} {
			if readRoles[role] {
				admitted = append(admitted, role)
			}
		}
		if len(admitted) == 0 {
			admitted = append(admitted, "no proven client role")
		}
		ta.Notes = append(ta.Notes, fmt.Sprintf("SELECT is role-restricted (TO %s), not public. Preserve this role restriction in the read handlers before serving this table.", strings.Join(admitted, ", ")))
	}
	// Owner-scoped CRUD runs as an authenticated caller. Every command we
	// report as admitted must have an applicable permissive policy; recognizing
	// the role names alone does not prove that. ALL covers each command, and
	// separate policies may together provide the required coverage.
	if uniform && owner != "" {
		if restrictions := ownerRoleRestrictions(allowed, commandRoles); len(restrictions) > 0 {
			ta.Access = AccessHandPort
			ta.Notes = append(ta.Notes, restrictions...)
			return ta
		}
	}
	denied := deniedCommands(allowed)
	switch {
	case uniform && owner != "":
		ta.Access = AccessOwner
		ta.Marker = "forge:owner=" + owner
		if len(denied) > 0 {
			ta.Notes = append(ta.Notes, fmt.Sprintf("Supabase let clients %s only, never %s: declare no client rpc for %s.", strings.Join(allowedCommands(allowed), "/"), strings.Join(denied, "/"), strings.Join(denied, "/")))
		}
	case publicRead:
		ta.Access = AccessPublicRead
		ta.Marker = "forge:public: Supabase RLS let every caller read it (USING true)"
		ta.Notes = append(ta.Notes, "Supabase let clients SELECT only: declare no client Create/Update/Delete rpc, or make them admin-only. An rpc that serves it signed out needs `auth_required: false`.")
	default:
		ta.Access = AccessHandPort
		ta.Notes = append(ta.Notes, handPortHint(ps, t, cat))
	}
	return ta
}

// ownerRoleRestrictions describes admitted commands that lack a policy for
// authenticated callers and therefore cannot safely receive an owner marker.
func ownerRoleRestrictions(allowed map[string]bool, commandRoles map[string]map[string]bool) []string {
	var restrictions []string
	for _, command := range allowedCommands(allowed) {
		roles := commandRoles[command]
		if roles["public"] || roles["authenticated"] {
			continue
		}
		admitted := "no proven client role"
		if roles["anon"] {
			admitted = "anon"
		}
		restrictions = append(restrictions, fmt.Sprintf("%s is role-restricted (TO %s): no applicable authenticated policy. Port this role restriction in the handlers before serving this table; an ownership marker cannot preserve it.", command, admitted))
	}
	return restrictions
}

// effectivePredicates resolves PostgreSQL's omitted policy expressions for
// each command. UPDATE/ALL reuse USING for an absent WITH CHECK; INSERT
// without WITH CHECK and any absent USING allow every row.
func effectivePredicates(p Policy) []string {
	using := firstNonEmpty(strings.TrimSpace(p.Using), "true")
	check := strings.TrimSpace(p.WithCheck)
	switch p.Command {
	case "SELECT", "DELETE":
		return []string{using}
	case "INSERT":
		return []string{firstNonEmpty(check, "true")}
	case "UPDATE", "ALL":
		return []string{using, firstNonEmpty(check, using)}
	default:
		return []string{"true"} // unknown commands must not imply ownership
	}
}

// handPortHint says what the policies amount to when they are close to a
// marker: an owner on writes with a public read (the posts shape).
func handPortHint(ps []Policy, t Table, cat *Catalog) string {
	writeOwner := ""
	var reads []string
	for _, p := range ps {
		if p.Command == "SELECT" {
			reads = append(reads, normalizeExpr(effectivePredicates(p)[0]))
			continue
		}
		for _, e := range effectivePredicates(p) {
			if o := ownerPredicate(e, t.Name, cat, t.Schema); o != "" && (writeOwner == "" || writeOwner == o) {
				writeOwner = o
			} else {
				writeOwner = "-"
			}
		}
	}
	if writeOwner != "" && writeOwner != "-" && !strings.Contains(writeOwner, ">") {
		return fmt.Sprintf("Writes are owner-only on %s, reads are wider (%s). Scope the writes in your handlers_crud.go shims (op.Fetch/op.Persist with `%s = caller`) and the List/Get reads with op.Filters on that read predicate OR the owner; see the forge skill db/crud-overrides.", writeOwner, strings.Join(reads, " OR "), writeOwner)
	}
	return "Port these policies by hand: the predicate goes into the generated ops' seams (op.Filters for List, the Fetch/Persist options for Get/Update/Delete) in your handlers_crud.go; see the forge skill db/crud-overrides. auth.jwt() claims are the caller's claims (middleware.GetUser)."
}

var commandOrder = []string{"SELECT", "INSERT", "UPDATE", "DELETE"}

func deniedCommands(allowed map[string]bool) []string {
	if allowed["ALL"] {
		return nil
	}
	var out []string
	for _, c := range commandOrder {
		if !allowed[c] {
			out = append(out, c)
		}
	}
	return out
}

func allowedCommands(allowed map[string]bool) []string {
	var out []string
	for _, c := range commandOrder {
		if allowed[c] || allowed["ALL"] {
			out = append(out, c)
		}
	}
	return out
}

// RowAccessMigration is the migration that declares the translated markers,
// or "" when no table has one. A table comment Supabase already had is kept
// in front of the marker: markers share a comment.
func RowAccessMigration(access []TableAccess, cat *Catalog) string {
	var b strings.Builder
	sorted := append([]TableAccess(nil), access...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Table < sorted[j].Table })
	for _, ta := range sorted {
		if ta.Marker == "" {
			continue
		}
		schema, name, _ := strings.Cut(ta.Table, ".")
		comment := ta.Marker
		if t := cat.Table(schema, name); t != nil && strings.TrimSpace(t.Comment) != "" {
			comment = strings.TrimSpace(t.Comment) + " " + ta.Marker
		}
		fmt.Fprintf(&b, "-- %s: %s\n", ta.Table, accessSummary(ta))
		fmt.Fprintf(&b, "COMMENT ON TABLE %s.%s IS %s;\n\n", quoteIdent(schema), quoteIdent(name), quoteLiteral(comment))
	}
	return b.String()
}

func accessSummary(ta TableAccess) string {
	switch ta.Access {
	case AccessOwner:
		names := make([]string, len(ta.Policies))
		for i, p := range ta.Policies {
			names[i] = fmt.Sprintf("%q (%s)", p.Name, p.Command)
		}
		return "the generated CRUD scopes every read and write to the caller, as RLS policies " + strings.Join(names, ", ") + " did"
	case AccessPublicRead:
		return "readable by every caller, as its RLS USING (true) policy made it"
	case AccessDenyAll:
		return "RLS was on with no policy: no client reached it"
	}
	return string(ta.Access)
}

func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
