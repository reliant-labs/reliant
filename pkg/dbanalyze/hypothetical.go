package dbanalyze

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrNoHypopg is ExplainHypothetical's refusal on a Source whose database
// lacks the hypopg extension: a Source is read-only, so the only index it can
// plan with is one hypopg imagines. Plan on a clone instead
// (CloneDatabase, then Session.ExplainHypothetical), which builds the index
// for real in a transaction it rolls back.
var ErrNoHypopg = errors.New("hypopg is not installed in the target database: plan the hypothetical index on a clone")

// How ExplainHypothetical made the planner see the indexes.
const (
	// HypotheticalHypopg: hypopg's hypopg_create_index, which writes only
	// the backend's own memory — safe on production, and instant.
	HypotheticalHypopg = "hypopg"
	// HypotheticalBuilt: the indexes were built for real (without
	// CONCURRENTLY) in a transaction that was rolled back: exact, but it
	// takes as long as the build and locks the table against writes while
	// it runs, so it is done only on a disposable database (a Session).
	HypotheticalBuilt = "built"
)

// HypotheticalPlan is a statement planned without, then with, indexes that
// do not exist.
type HypotheticalPlan struct {
	// Query is the statement planned.
	Query string `json:"query"`
	// Method is HypotheticalHypopg or HypotheticalBuilt.
	Method string `json:"method"`
	// Indexes are the hypothetical indexes, in the order given.
	Indexes []HypotheticalIndex `json:"indexes"`
	// Before and After are the plans without and with them.
	Before *PlanNode `json:"before"`
	After  *PlanNode `json:"after"`
	// BeforeCost and AfterCost are the plans' total estimated costs.
	BeforeCost float64 `json:"before_cost"`
	AfterCost  float64 `json:"after_cost"`
}

// HypotheticalIndex is one index a HypotheticalPlan planned with.
type HypotheticalIndex struct {
	// Definition is the CREATE INDEX statement as given.
	Definition string `json:"definition"`
	// Name is the index's name in the After plan (hypopg names it
	// "<oid>btree_<table>_<column>").
	Name string `json:"name"`
	// Used reports whether the After plan reads it.
	Used bool `json:"used"`
	// names includes the partition indexes created with a partitioned parent.
	names []string
}

// Improves reports whether the hypothetical indexes made the plan cheaper
// and the plan reads at least one of them.
func (p *HypotheticalPlan) Improves() bool {
	if p == nil || p.AfterCost >= p.BeforeCost {
		return false
	}
	for _, ix := range p.Indexes {
		if ix.Used {
			return true
		}
	}
	return false
}

// ExplainHypothetical plans query on the target with and without the
// indexes — each a CREATE INDEX statement, such as a finding's SuggestedSQL
// — none of which exists or comes to exist. It needs hypopg in the target
// database (CREATE EXTENSION hypopg), and returns ErrNoHypopg without it:
// the target is never written. EXPLAIN never runs the statement; a $n
// parameter is planned generically (postgres 16 and newer).
func (s *Source) ExplainHypothetical(ctx context.Context, query string, indexes []string) (*HypotheticalPlan, error) {
	req, err := newHypothetical(query, indexes)
	if err != nil {
		return nil, err
	}
	pg := s.conn.PgConn()
	schema, err := hypopgSchema(ctx, pg)
	if err != nil {
		return nil, err
	}
	if schema == "" {
		return nil, ErrNoHypopg
	}
	return req.withHypopg(ctx, pg, schema)
}

// ExplainHypothetical plans query on the session's database with and
// without the indexes, as Source.ExplainHypothetical does: with hypopg when
// the database has it, else by building them (CONCURRENTLY dropped) in a
// transaction it rolls back, which leaves the database as it was. It runs
// between migration files.
func (s *Session) ExplainHypothetical(ctx context.Context, query string, indexes []string) (*HypotheticalPlan, error) {
	if s.tx != nil {
		return nil, errors.New("explain inside a migration file's transaction")
	}
	req, err := newHypothetical(query, indexes)
	if err != nil {
		return nil, err
	}
	var plan *HypotheticalPlan
	// Raw holds conn exclusively while the plans are read off its pgx
	// connection, and the connection leaves it idle, outside a transaction.
	err = s.conn.Raw(func(any) error {
		schema, err := hypopgSchema(ctx, s.pg)
		if err != nil {
			return err
		}
		if schema != "" {
			plan, err = req.withHypopg(ctx, s.pg, schema)
		} else {
			plan, err = req.built(ctx, s.pg)
		}
		return err
	})
	return plan, err
}

type hypothetical struct {
	query   string
	indexes []string
}

// createIndexRE matches a CREATE INDEX statement's head, capturing what
// comes before and after CONCURRENTLY.
var createIndexRE = regexp.MustCompile(`(?is)^(\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+)(CONCURRENTLY\s+)?(.*)$`)

func newHypothetical(query string, indexes []string) (*hypothetical, error) {
	stmts := SplitStatements(query)
	if len(stmts) != 1 {
		return nil, fmt.Errorf("explain one statement, not %d", len(stmts))
	}
	if kw, ok := queryStatement(stmts[0].SQL); !ok {
		return nil, fmt.Errorf("only a query statement is planned, not %s", kw)
	}
	if len(indexes) == 0 {
		return nil, errors.New("name at least one hypothetical index")
	}
	h := &hypothetical{query: stmts[0].SQL}
	for _, ix := range indexes {
		st := SplitStatements(ix)
		if len(st) != 1 {
			return nil, fmt.Errorf("a hypothetical index is one CREATE INDEX statement, not %d statements: %q", len(st), ix)
		}
		m := createIndexRE.FindStringSubmatch(st[0].SQL)
		if m == nil {
			return nil, fmt.Errorf("a hypothetical index is a CREATE INDEX statement: %q", ix)
		}
		// Neither a transaction nor hypopg takes CONCURRENTLY.
		h.indexes = append(h.indexes, m[1]+m[3])
	}
	return h, nil
}

// hypopgSchema is the schema hypopg is installed in, "" when it is not.
func hypopgSchema(ctx context.Context, pg *pgconn.PgConn) (string, error) {
	res, err := pg.Exec(ctx, `SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'hypopg'`).ReadAll()
	if err != nil {
		return "", fmt.Errorf("look for hypopg: %w", err)
	}
	if len(res) != 1 || len(res[0].Rows) == 0 {
		return "", nil
	}
	return string(res[0].Rows[0][0]), nil
}

// withHypopg plans the statement, adds the indexes with hypopg, plans it
// again and removes them, in a read-only transaction.
func (h *hypothetical) withHypopg(ctx context.Context, pg *pgconn.PgConn, schema string) (*HypotheticalPlan, error) {
	plan := &HypotheticalPlan{Query: h.query, Method: HypotheticalHypopg}
	err := inTx(ctx, pg, "BEGIN TRANSACTION READ ONLY", func() error {
		before, err := explainOn(ctx, pg, h.query)
		if err != nil {
			return err
		}
		for _, def := range h.indexes {
			res := pg.ExecParams(ctx, "SELECT indexname FROM "+quoteIdent(schema)+".hypopg_create_index($1)",
				[][]byte{[]byte(def)}, nil, nil, nil).Read()
			if res.Err != nil {
				return fmt.Errorf("hypopg_create_index(%q): %w", def, res.Err)
			}
			if len(res.Rows) != 1 {
				return fmt.Errorf("hypopg_create_index(%q) made %d indexes, not one", def, len(res.Rows))
			}
			plan.Indexes = append(plan.Indexes, HypotheticalIndex{Definition: def, Name: string(res.Rows[0][0])})
		}
		after, err := explainOn(ctx, pg, h.query)
		if err != nil {
			return err
		}
		plan.finish(before, after)
		return nil
	})
	// hypopg state survives rollback. Reset only once inTx has left the
	// transaction, including when an error aborted it.
	if _, cleanupErr := pg.Exec(context.WithoutCancel(ctx), "SELECT "+quoteIdent(schema)+".hypopg_reset()").ReadAll(); cleanupErr != nil {
		_ = pg.Close(context.WithoutCancel(ctx))
		err = errors.Join(err, fmt.Errorf("reset hypopg (connection closed): %w", cleanupErr))
	}
	return plan, err
}

// built plans the statement, builds the indexes, plans it again, and rolls
// all of it back.
func (h *hypothetical) built(ctx context.Context, pg *pgconn.PgConn) (*HypotheticalPlan, error) {
	plan := &HypotheticalPlan{Query: h.query, Method: HypotheticalBuilt}
	err := inTx(ctx, pg, "BEGIN", func() error {
		before, err := explainOn(ctx, pg, h.query)
		if err != nil {
			return err
		}
		for _, def := range h.indexes {
			// The index built is the one that was not there before it.
			existing, err := scalar(ctx, pg, "SELECT COALESCE(array_agg(oid), '{}')::text FROM pg_class WHERE relkind IN ('i', 'I')")
			if err != nil {
				return err
			}
			if _, err := pg.Exec(ctx, def).ReadAll(); err != nil {
				return fmt.Errorf("build %q: %w", def, err)
			}
			// Keep the parent as Name, but match every child the planner reads.
			res, err := pg.Exec(ctx, "SELECT relname FROM pg_class WHERE relkind IN ('i', 'I') AND NOT (oid = ANY ('"+
				existing+"'::oid[])) ORDER BY relkind = 'I' DESC, oid").ReadAll()
			if err != nil {
				return fmt.Errorf("find the index %q built: %w", def, err)
			}
			if len(res) != 1 || len(res[0].Rows) == 0 {
				return fmt.Errorf("no index built by %q", def)
			}
			ix := HypotheticalIndex{Definition: def, Name: string(res[0].Rows[0][0])}
			for _, row := range res[0].Rows {
				ix.names = append(ix.names, string(row[0]))
			}
			plan.Indexes = append(plan.Indexes, ix)
		}
		// The new indexes have no statistics of their own; the table's
		// are what the planner sizes them by.
		after, err := explainOn(ctx, pg, h.query)
		if err != nil {
			return err
		}
		plan.finish(before, after)
		return nil
	})
	return plan, err
}

func (p *HypotheticalPlan) finish(before, after *rawPlan) {
	p.Before, p.After = before.trim(), after.trim()
	p.BeforeCost, p.AfterCost = before.Cost, after.Cost
	after.walk(func(n *rawPlan) {
		for i := range p.Indexes {
			if n.Index != "" && (n.Index == p.Indexes[i].Name || slices.Contains(p.Indexes[i].names, n.Index)) {
				p.Indexes[i].Used = true
			}
		}
	})
}

// inTx runs fn in a transaction begun with begin, and always rolls it back.
func inTx(ctx context.Context, pg *pgconn.PgConn, begin string, fn func() error) error {
	if _, err := pg.Exec(ctx, begin).ReadAll(); err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _, _ = pg.Exec(context.WithoutCancel(ctx), "ROLLBACK").ReadAll() }()
	return fn()
}

// explainOn plans query (never runs it), generically when the server can
// (postgres 16+), over the simple query protocol so $n parameters need no
// values.
func explainOn(ctx context.Context, pg *pgconn.PgConn, query string) (*rawPlan, error) {
	opts := "VERBOSE, FORMAT JSON"
	if pg.ParameterStatus("server_version") != "" && serverMajor(pg.ParameterStatus("server_version")) >= 16 {
		opts = "GENERIC_PLAN, " + opts
	}
	res, err := pg.Exec(ctx, "EXPLAIN ("+opts+") "+query).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("explain: %w", err)
	}
	if len(res) != 1 || len(res[0].Rows) != 1 || len(res[0].Rows[0]) != 1 {
		return nil, fmt.Errorf("EXPLAIN returned %d result(s), not one plan", len(res))
	}
	return parsePlan(res[0].Rows[0][0])
}

// serverMajor reads the major of a server_version ("16.9", "18.1 (Debian …)").
func serverMajor(v string) int {
	n := 0
	for _, c := range v {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func scalar(ctx context.Context, pg *pgconn.PgConn, q string) (string, error) {
	res, err := pg.Exec(ctx, q).ReadAll()
	if err != nil {
		return "", err
	}
	if len(res) != 1 || len(res[0].Rows) != 1 {
		return "", errors.New("no row")
	}
	return strings.Clone(string(res[0].Rows[0][0])), nil
}
