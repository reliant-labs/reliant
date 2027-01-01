package dbmask

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/reliant-labs/forge/pkg/internal/sqlrows"
	"github.com/reliant-labs/forge/pkg/schemadef"
)

// Classification says who decided a column's strategy, in precedence order:
// a policy override beats a marker, which beats everything derived.
type Classification string

const (
	// ByPolicy is an override in Policy.Tables[…].Columns.
	ByPolicy Classification = "policy"
	// BySecret is a `forge:secret` column: always nulled (hashed when NOT
	// NULL). A policy may only null, hash or fully redact one.
	BySecret Classification = "secret"
	// ByMarker is a `forge:pii=<kind>` or `forge:public — <reason>` column
	// comment.
	ByMarker Classification = "marker"
	// ByForeignKey is a column that references another: it is written exactly
	// as the column it references, so the reference still holds (or nulled,
	// when the referenced table keeps no rows).
	ByForeignKey Classification = "foreign-key"
	// ByKey is a primary-key column, or one a foreign key references, that
	// nothing marks: copied.
	ByKey Classification = "key"
	// ByTablePublic is an unmarked column of a table declared
	// `forge:public — <reason>`: copied.
	ByTablePublic Classification = "table-public"
	// ByType is a column whose type holds no free-form data (numbers,
	// booleans, times, uuids, enums): copied.
	ByType Classification = "type"
	// ByUnclassified is a text-like column nothing classifies, written by
	// Policy.Unclassified.
	ByUnclassified Classification = "unclassified"
)

// ColumnPlan is one column's resolved strategy.
type ColumnPlan struct {
	Name         string
	Strategy     Strategy
	ClassifiedBy Classification
	Type         ColumnType
	NotNull      bool
	Unique       bool
	MaxChars     int
}

func (c ColumnPlan) field() Field {
	return Field{Type: c.Type, MaxChars: c.MaxChars, Unique: c.Unique}
}

// TablePlan is one table's resolved plan.
type TablePlan struct {
	Schema, Name string
	Rows         Rows
	// Where is the policy's own predicate, "" when it declares none.
	Where string
	// Columns are the columns the copy writes, in table order. Generated
	// columns are not among them: the target computes them from the masked
	// values.
	Columns []ColumnPlan
	// Generated names the generated columns left to the target.
	Generated []string
	// Keep is the predicate selecting the rows the copy keeps, over the table
	// aliased as t0: the policy's own Where, widened by the rows that other
	// kept rows reference. "" keeps every row; "FALSE" keeps none.
	Keep string
}

// Column returns the plan of the named column.
func (t TablePlan) Column(name string) (ColumnPlan, bool) {
	for _, c := range t.Columns {
		if c.Name == name {
			return c, true
		}
	}
	return ColumnPlan{}, false
}

func (t TablePlan) ident() string { return pgx.Identifier{t.Schema, t.Name}.Sanitize() }

func (t TablePlan) qualified() string { return t.Schema + "." + t.Name }

// Plan is a resolved masking plan: every table of the source, in the order a
// copy loads them (a table after the tables it references).
type Plan struct {
	Tables []TablePlan
}

// Table returns the plan of the named table (bare or schema-qualified).
func (p *Plan) Table(name string) (TablePlan, bool) {
	for _, t := range p.Tables {
		if t.Name == name || t.qualified() == name {
			return t, true
		}
	}
	return TablePlan{}, false
}

// PlanError is every reason a policy cannot be planned against a schema.
type PlanError struct {
	Problems []string
}

func (e *PlanError) Error() string {
	return "dbmask: the masking policy cannot be planned:\n  - " + strings.Join(e.Problems, "\n  - ")
}

type tableKey struct{ schema, name string }

type fkGroup struct {
	name             string
	child, parent    tableKey
	cols, parentCols []string
}

// planner holds the state of one NewPlan.
type planner struct {
	schema   Schema
	policy   Policy
	tables   map[tableKey]*TablePlan
	sources  map[tableKey]schemadef.Table
	order    []tableKey
	fks      []fkGroup
	problems []string
	seen     map[string]bool
}

func (p *planner) problem(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if !p.seen[msg] {
		p.seen[msg] = true
		p.problems = append(p.problems, msg)
	}
}

// NewPlan resolves policy against schema: every column's strategy and who
// decided it, every table's rows. It reads no data. A policy naming a table
// or column the schema lacks, a strategy a column's type cannot take, a NOT
// NULL column the plan would null, an unclassified column under
// UnclassifiedRefuse, or a subset through a foreign-key cycle is a
// *PlanError listing them all.
func NewPlan(schema Schema, policy Policy) (*Plan, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	p := &planner{
		schema: schema, policy: policy,
		tables:  map[tableKey]*TablePlan{},
		sources: map[tableKey]schemadef.Table{},
		seen:    map[string]bool{},
	}
	for _, t := range schema.Tables {
		if t.IsView {
			continue
		}
		k := tableKey{t.Schema, t.Name}
		p.sources[k] = t
		p.order = append(p.order, k)
	}
	sort.Slice(p.order, func(i, j int) bool {
		a, b := p.order[i], p.order[j]
		return a.schema < b.schema || (a.schema == b.schema && a.name < b.name)
	})
	overrides := p.resolvePolicyTables()
	for _, k := range p.order {
		p.planTable(p.sources[k], overrides[k])
	}
	p.collectForeignKeys()
	p.propagateReferences()
	p.checkPartitions()
	p.checkColumns()
	p.subset()
	if len(p.problems) > 0 {
		return nil, &PlanError{Problems: p.problems}
	}
	plan := &Plan{}
	for _, k := range p.loadOrder() {
		plan.Tables = append(plan.Tables, *p.tables[k])
	}
	return plan, nil
}

// resolvePolicyTables maps each policy table name to the table it names.
func (p *planner) resolvePolicyTables() map[tableKey]TablePolicy {
	out := map[tableKey]TablePolicy{}
	for _, name := range sortedKeys(p.policy.Tables) {
		var matches []tableKey
		for _, k := range p.order {
			if k.name == name || k.schema+"."+k.name == name {
				matches = append(matches, k)
			}
		}
		switch len(matches) {
		case 0:
			p.problem("masking policy names table %s, which the schema does not have", name)
		case 1:
			out[matches[0]] = p.policy.Tables[name]
		default:
			p.problem("masking policy names table %s, which %d schemas hold — qualify it (%s.%s)", name, len(matches), matches[0].schema, name)
		}
	}
	return out
}

func (p *planner) planTable(t schemadef.Table, tp TablePolicy) {
	plan := &TablePlan{Schema: t.Schema, Name: t.Name, Rows: RowsAll, Where: strings.TrimSpace(tp.Where)}
	if tp.Rows == RowsNone {
		plan.Rows = RowsNone
	}
	unique := uniqueColumns(t)
	// A key column: the primary key, a column a foreign key references, or a
	// foreign-key column itself.
	referenced := map[string]bool{}
	for _, fk := range t.ForeignKeys {
		referenced[fk.Column] = true
	}
	for _, other := range p.schema.Tables {
		for _, fk := range other.ForeignKeys {
			if fk.RefTable == t.Name && other.Schema == t.Schema {
				referenced[fk.RefColumn] = true
			}
		}
	}
	tableMarker, tableReason, _ := t.ScopeExemption()
	tablePublic := tableMarker == schemadef.TableMarkerPublic && tableReason != ""
	for _, name := range sortedKeys(tp.Columns) {
		if !slices.ContainsFunc(t.Columns, func(c schemadef.Column) bool { return c.Name == name }) {
			p.problem("masking policy names column %s.%s, which the table does not have", t.Name, name)
		}
	}
	for _, c := range t.Columns {
		if c.IsGenerated {
			plan.Generated = append(plan.Generated, c.Name)
			if _, ok := tp.Columns[c.Name]; ok {
				p.problem("masking policy sets a strategy on %s.%s, a generated column the target computes from the masked columns — drop the override", t.Name, c.Name)
			}
			continue
		}
		cp := ColumnPlan{
			Name: c.Name, Type: p.schema.typeOf(t, c), NotNull: c.NotNull || c.IsPK,
			Unique: unique[c.Name], MaxChars: c.MaxChars,
		}
		if cp.Type.Array && cp.Type.Class == ClassJSON {
			cp.Type.Class = ClassOther // an array of documents: no element-wise masking
		}
		p.classify(t, c, &cp, tp.Columns, referenced[c.Name] || c.IsPK, tablePublic)
		plan.Columns = append(plan.Columns, cp)
	}
	p.tables[tableKey{t.Schema, t.Name}] = plan
}

// classify resolves one column, in precedence order.
func (p *planner) classify(t schemadef.Table, c schemadef.Column, cp *ColumnPlan, overrides map[string]Strategy, key, tablePublic bool) {
	where := t.Name + "." + c.Name
	if s, ok := overrides[c.Name]; ok {
		cp.Strategy, cp.ClassifiedBy = s, ByPolicy
		if c.DeclaresSecret() && s != StrategyNull && s != StrategyHash && s != StrategyRedact {
			p.problem("masking policy writes %s, a forge:secret column, with %s — a credential is never copied; use null, hash or redact, or drop the override", where, s)
		}
		if !cp.Type.Class.accepts(s) {
			p.problem("masking policy writes %s (%s) with %s, which that type cannot take — use one of %s", where, cp.Type.Name, s, cp.Type.Class.acceptedStrategies())
		}
		return
	}
	if c.DeclaresSecret() {
		cp.ClassifiedBy = BySecret
		cp.Strategy = StrategyNull
		if cp.NotNull {
			cp.Strategy = p.adapt(StrategyHash, cp, where)
		}
		return
	}
	if c.DeclaresPII() {
		kind, ok := c.PII()
		if !ok {
			kind = schemadef.PIIText
		}
		cp.ClassifiedBy = ByMarker
		cp.Strategy = p.adapt(piiStrategy(kind), cp, where)
		return
	}
	if reason, declared := c.PublicReason(); declared && reason != "" {
		cp.Strategy, cp.ClassifiedBy = StrategyKeep, ByMarker
		return
	}
	if key {
		cp.Strategy, cp.ClassifiedBy = StrategyKeep, ByKey
		return
	}
	if !cp.Type.Class.maskable() && cp.Type.Class != ClassOther {
		cp.Strategy, cp.ClassifiedBy = StrategyKeep, ByType
		return
	}
	if tablePublic {
		cp.Strategy, cp.ClassifiedBy = StrategyKeep, ByTablePublic
		return
	}
	cp.ClassifiedBy = ByUnclassified
	switch p.policy.unclassified() {
	case UnclassifiedCopy:
		cp.Strategy = StrategyKeep
	case UnclassifiedRefuse:
		cp.Strategy = StrategyKeep
		p.problem("%s (%s) is unclassified and the policy refuses unclassified columns — mark it in a migration (forge:pii=<kind> or forge:public — <reason>) or set its strategy in the policy", where, cp.Type.Name)
	default:
		if s := cp.Type.Class.defaultStrategy(); s != "" {
			cp.Strategy = s
			return
		}
		// A type masking cannot fake (geometric, xml, composite, …): null it
		// where the column allows, and ask otherwise.
		cp.Strategy = StrategyNull
		if cp.NotNull {
			p.problem("%s is NOT NULL of type %s, which masking cannot fake — classify it: forge:public — <reason> to copy it, or a policy strategy (keep or null)", where, cp.Type.Name)
		}
	}
}

// adapt fits a strategy a marker asks for to the column's type: a
// forge:pii=phone on a bigint column is hashed, since the type cannot hold a
// formatted phone number.
func (p *planner) adapt(s Strategy, cp *ColumnPlan, where string) Strategy {
	class := cp.Type.Class
	switch {
	case class.accepts(s):
		return s
	case class.defaultStrategy() != "":
		return class.defaultStrategy()
	case class.accepts(StrategyHash):
		return StrategyHash
	case !cp.NotNull:
		return StrategyNull
	}
	p.problem("%s is NOT NULL of type %s, which masking cannot fake — set its strategy in the policy (keep or null)", where, cp.Type.Name)
	return StrategyNull
}

func piiStrategy(kind string) Strategy {
	switch kind {
	case schemadef.PIIEmail:
		return StrategyEmail
	case schemadef.PIIName:
		return StrategyName
	case schemadef.PIIPhone:
		return StrategyPhone
	case schemadef.PIIAddress:
		return StrategyAddress
	case schemadef.PIIJSON:
		return StrategyJSONRedact
	case schemadef.PIIIP:
		return StrategyIP
	}
	return StrategyText
}

func uniqueColumns(t schemadef.Table) map[string]bool {
	out := map[string]bool{}
	for _, c := range t.PKCols {
		out[c] = true
	}
	for _, ix := range t.Indexes {
		if ix.Unique {
			for _, c := range ix.Columns {
				out[c] = true
			}
		}
	}
	return out
}

// collectForeignKeys groups every foreign key by constraint, keeping only
// those whose both ends are planned tables.
func (p *planner) collectForeignKeys() {
	for _, k := range p.order {
		t := p.sources[k]
		byName := map[string]*fkGroup{}
		var names []string
		for _, fk := range t.ForeignKeys {
			parent := tableKey{t.Schema, fk.RefTable}
			if _, ok := p.tables[parent]; !ok {
				continue
			}
			g, ok := byName[fk.Name]
			if !ok {
				g = &fkGroup{name: fk.Name, child: k, parent: parent}
				byName[fk.Name] = g
				names = append(names, fk.Name)
			}
			g.cols = append(g.cols, fk.Column)
			g.parentCols = append(g.parentCols, fk.RefColumn)
		}
		for _, n := range names {
			p.fks = append(p.fks, *byName[n])
		}
	}
}

// propagateReferences writes every referencing column as the column it
// references, so a masked key stays joined to its references. A reference
// into a table that keeps no rows is nulled instead.
func (p *planner) propagateReferences() {
	// Refusals are meaningful only once every parent strategy has settled.
	for pass := 0; pass <= len(p.order)+1; pass++ {
		if !p.propagateReferencePass(false) {
			p.propagateReferencePass(true)
			return
		}
	}
	p.problem("foreign keys form a cycle whose columns are classified differently — classify them alike")
}

func (p *planner) propagateReferencePass(validate bool) bool {
	problem := func(format string, args ...any) {
		if validate {
			p.problem(format, args...)
		}
	}
	changed := false
	for _, g := range p.fks {
		child, parent := p.tables[g.child], p.tables[g.parent]
		if child.Rows == RowsNone {
			continue
		}
		for i, colName := range g.cols {
			cc := columnPtr(child, colName)
			pc := columnPtr(parent, g.parentCols[i])
			if cc == nil || pc == nil {
				continue
			}
			want := pc.Strategy
			if parent.Rows == RowsNone {
				want = StrategyNull
				if cc.NotNull {
					problem("%s keeps no rows, but %s.%s references it and is NOT NULL — give %s rows = none too, or keep %s's rows",
						parent.Name, child.Name, colName, child.Name, parent.Name)
					continue
				}
			}
			if want == StrategyKeep && cc.Strategy != StrategyKeep {
				problem("%s.%s requires masking but references kept key %s.%s — classify both ends compatibly; private values must not be copied", child.Name, colName, parent.Name, pc.Name)
				continue
			}
			if want != StrategyKeep && want != StrategyNull {
				if cc.Type != pc.Type || cc.MaxChars != pc.MaxChars {
					problem("%s.%s and referenced %s.%s have incompatible masking types or character caps — use identical types and caps", child.Name, colName, parent.Name, pc.Name)
					continue
				}
				// Formatting must be shared even when only one end is unique.
				if cc.Unique != pc.Unique {
					cc.Unique, pc.Unique = true, true
					changed = true
				}
			}
			if cc.Strategy == want {
				continue
			}
			if cc.ClassifiedBy == ByPolicy {
				problem("masking policy writes %s.%s with %s, but it references %s.%s, written with %s — a reference must be written as the column it references; drop the override",
					child.Name, colName, cc.Strategy, parent.Name, g.parentCols[i], want)
				continue
			}
			cc.Strategy, cc.ClassifiedBy = want, ByForeignKey
			changed = true
		}
	}
	return changed
}

func columnPtr(t *TablePlan, name string) *ColumnPlan {
	for i := range t.Columns {
		if t.Columns[i].Name == name {
			return &t.Columns[i]
		}
	}
	return nil
}

// checkPartitions checks private markers that are not inherited by the root.
// A descendant is read through the root, so its own policy cannot mask it.
func (p *planner) checkPartitions() {
	for _, part := range p.schema.partitions {
		root := p.tables[part.root]
		if root != nil && root.Rows == RowsNone {
			continue
		}
		for _, c := range part.table.Columns {
			if !c.DeclaresSecret() && !c.DeclaresPII() {
				continue
			}
			var resolved *ColumnPlan
			if root != nil {
				resolved = columnPtr(root, c.Name)
			}
			if resolved != nil {
				leaf := *resolved
				p.classify(part.table, c, &leaf, nil, false, false)
				if resolved.Strategy != StrategyKeep && (resolved.Strategy == StrategyNull || resolved.Strategy == leaf.Strategy) {
					continue
				}
			}
			p.problem("partition %s.%s.%s has a private classification incompatible with root %s.%s — mask the root column compatibly", part.table.Schema, part.table.Name, c.Name, part.root.schema, part.root.name)
		}
	}
}

// checkColumns refuses what no copy could write: NULL into a NOT NULL
// column, a constant into a unique one.
func (p *planner) checkColumns() {
	for _, k := range p.order {
		t := p.tables[k]
		// FK propagation replaces ClassifiedBy, so consult the original schema
		// markers when checking the final strategy. A reference must not turn
		// a credential's null/hash into shape-preserving masking.
		for _, source := range p.sources[k].Columns {
			c := columnPtr(t, source.Name)
			if source.DeclaresSecret() && c != nil && c.Strategy != StrategyNull && c.Strategy != StrategyHash && c.Strategy != StrategyRedact {
				p.problem("%s.%s is a forge:secret column resolved to %s — use null, hash or redact and classify both ends of any reference compatibly", t.Name, c.Name, c.Strategy)
			}
		}
		for _, c := range t.Columns {
			switch {
			case c.Strategy == StrategyNull && c.NotNull && c.ClassifiedBy == ByPolicy:
				p.problem("masking policy nulls %s.%s, which is NOT NULL — use another strategy", t.Name, c.Name)
			case c.Strategy == StrategyRedact && c.Unique && c.Type.Class != ClassSearch:
				p.problem("%s.%s is unique, and %s writes one constant into every row — use hash or text", t.Name, c.Name, c.Strategy)
			}
		}
	}
}

// subset computes every table's Keep predicate: its own rows, plus the rows
// kept rows of other tables reference.
func (p *planner) subset() {
	for _, k := range p.order {
		t := p.tables[k]
		alias := 0
		keep, err := p.keepPredicate(k, "t0", &alias, nil)
		if err != nil {
			p.problem("%s", err)
			continue
		}
		t.Keep = keep
	}
}

// keepPredicate is the SQL predicate over table k aliased as alias that
// selects the rows a copy keeps, "" for every row.
func (p *planner) keepPredicate(k tableKey, alias string, counter *int, stack []tableKey) (string, error) {
	t := p.tables[k]
	if t.Rows == RowsNone {
		return "FALSE", nil
	}
	if t.Where == "" {
		return "", nil
	}
	if slices.Contains(stack, k) {
		path := make([]string, 0, len(stack)+1)
		for _, s := range stack {
			path = append(path, s.name)
		}
		path = append(path, k.name)
		return "", fmt.Errorf("the rows of %s are subset with where, and kept rows reach it again through a foreign-key cycle (%s): subsetting through a cycle is not supported — subset a table outside the cycle, or keep all of its rows",
			k.name, strings.Join(path, " → "))
	}
	stack = append(stack, k)
	terms := []string{"(" + t.Where + ")"}
	for _, g := range p.fks {
		if g.parent != k || p.tables[g.child].Rows == RowsNone {
			continue
		}
		*counter++
		child := fmt.Sprintf("t%d", *counter)
		conds := make([]string, len(g.cols))
		for i := range g.cols {
			conds[i] = fmt.Sprintf("%s.%s = %s.%s", child, pgx.Identifier{g.cols[i]}.Sanitize(), alias, pgx.Identifier{g.parentCols[i]}.Sanitize())
		}
		sub, err := p.keepPredicate(g.child, child, counter, stack)
		if err != nil {
			return "", err
		}
		if sub != "" {
			conds = append(conds, "("+sub+")")
		}
		terms = append(terms, fmt.Sprintf("EXISTS (SELECT 1 FROM %s AS %s WHERE %s)", p.tables[g.child].ident(), child, strings.Join(conds, " AND ")))
	}
	return strings.Join(terms, " OR "), nil
}

// loadOrder is every table after the tables it references. Tables in a
// reference cycle come last, in name order; a copy defers what it can.
func (p *planner) loadOrder() []tableKey {
	deps := map[tableKey]map[tableKey]bool{}
	for _, k := range p.order {
		deps[k] = map[tableKey]bool{}
	}
	for _, g := range p.fks {
		if g.child != g.parent {
			deps[g.child][g.parent] = true
		}
	}
	var out []tableKey
	done := map[tableKey]bool{}
	for len(out) < len(p.order) {
		progressed := false
		for _, k := range p.order {
			if done[k] {
				continue
			}
			ready := true
			for d := range deps[k] {
				if !done[d] {
					ready = false
					break
				}
			}
			if ready {
				out = append(out, k)
				done[k] = true
				progressed = true
			}
		}
		if !progressed {
			for _, k := range p.order {
				if !done[k] {
					out = append(out, k)
					done[k] = true
				}
			}
		}
	}
	return out
}

// CheckPredicates plans every table's Keep predicate on the database q is
// connected to (EXPLAIN, which runs nothing), so a where that does not parse,
// names a column the table lacks, or does not plan is reported before a copy
// starts. It is what `forge lint` runs against a migrated shadow database.
func (p *Plan) CheckPredicates(ctx context.Context, q schemadef.Queryer) error {
	var problems []string
	for _, t := range p.Tables {
		if t.Where == "" {
			continue
		}
		explain := fmt.Sprintf("EXPLAIN SELECT 1 FROM %s AS t0 WHERE %s", t.ident(), t.Keep)
		if err := sqlrows.Each(ctx, q, explain, nil, func(*sql.Rows) error { return nil }); err != nil {
			problems = append(problems, fmt.Sprintf("table %s: where %q does not plan: %v", t.Name, t.Where, err))
		}
	}
	if len(problems) > 0 {
		return &PlanError{Problems: problems}
	}
	return nil
}
