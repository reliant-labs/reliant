package dbmask

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Options tunes a Copy.
type Options struct {
	// Salt keys every masking strategy (at least 16 bytes). Nil draws a
	// random key for this copy alone: masking is then consistent within the
	// copy (joins hold) but not across two copies. Keep a key that must be
	// stable across refreshes in the environment that holds the source; it
	// never belongs in the copy.
	Salt []byte
	// OnTable, when set, is called after each table is loaded.
	OnTable func(TableResult)
}

// TableResult is what a Copy wrote into one table.
type TableResult struct {
	Schema, Table string
	Rows          int64
}

// Result is what a Copy wrote.
type Result struct {
	Tables []TableResult
}

// Rows is the total row count written.
func (r *Result) Rows() int64 {
	var n int64
	for _, t := range r.Tables {
		n += t.Rows
	}
	return n
}

// ErrTargetNotEmpty is returned when a table Copy would load already holds
// rows. dbmask builds into a new database and never merges into one.
var ErrTargetNotEmpty = errors.New("dbmask: the target table already holds rows")

// Copy writes the plan's masked copy of source into target.
//
// source is only read: one REPEATABLE READ READ ONLY transaction, so every
// table is read from one snapshot and the kept rows' references agree.
// target must already hold the schema (the same migrations applied) and no
// rows in any table the plan loads: a table that holds rows is refused with
// ErrTargetNotEmpty, which is also what keeps a copy from ever being written
// over its own source. A table the plan keeps no rows of may hold rows a
// migration inserted (lookup data); it is left alone.
//
// The load is one transaction on target: deferrable constraints are
// deferred, user triggers of the loaded tables are disabled while they load
// (so an audit or updated_at trigger records nothing about the copy; this
// needs the role to own the tables, as the role that created the database
// and ran its migrations does), and each identity or serial sequence is
// moved past the largest copied key. Nothing is committed unless every table
// loads. The loaded tables are ANALYZEd afterwards.
func Copy(ctx context.Context, source, target *pgx.Conn, plan *Plan, opts Options) (*Result, error) {
	salt := opts.Salt
	if salt == nil {
		salt = make([]byte, 32)
		if _, err := rand.Read(salt); err != nil {
			return nil, fmt.Errorf("dbmask: draw a masking key: %w", err)
		}
	}
	m, err := NewMasker(salt)
	if err != nil {
		return nil, err
	}
	if err := checkTarget(ctx, target, plan); err != nil {
		return nil, err
	}

	if _, err := source.Exec(ctx, "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY"); err != nil {
		return nil, fmt.Errorf("dbmask: open the source snapshot: %w", err)
	}
	defer func() { _, _ = source.Exec(context.WithoutCancel(ctx), "ROLLBACK") }()

	if _, err := target.Exec(ctx, "BEGIN"); err != nil {
		return nil, fmt.Errorf("dbmask: begin the target load: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = target.Exec(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if _, err := target.Exec(ctx, "SET CONSTRAINTS ALL DEFERRED"); err != nil {
		return nil, fmt.Errorf("dbmask: defer constraints: %w", err)
	}

	loaded := loadedTables(plan)
	for _, t := range loaded {
		if _, err := target.Exec(ctx, "ALTER TABLE "+t.ident()+" DISABLE TRIGGER USER"); err != nil {
			return nil, fmt.Errorf("dbmask: disable the user triggers of %s while it loads (the role must own the table): %w", t.qualified(), err)
		}
	}
	res := &Result{}
	for _, t := range loaded {
		n, err := copyTable(ctx, source, target, m, t)
		if err != nil {
			return nil, fmt.Errorf("dbmask: copy %s: %w", t.qualified(), err)
		}
		tr := TableResult{Schema: t.Schema, Table: t.Name, Rows: n}
		res.Tables = append(res.Tables, tr)
		if opts.OnTable != nil {
			opts.OnTable(tr)
		}
	}
	for _, t := range loaded {
		if _, err := target.Exec(ctx, "ALTER TABLE "+t.ident()+" ENABLE TRIGGER USER"); err != nil {
			return nil, fmt.Errorf("dbmask: re-enable the user triggers of %s: %w", t.qualified(), err)
		}
		if err := advanceSequences(ctx, target, t); err != nil {
			return nil, err
		}
	}
	if _, err := target.Exec(ctx, "COMMIT"); err != nil {
		return nil, fmt.Errorf("dbmask: commit the target load (a deferred constraint may have failed): %w", err)
	}
	committed = true
	for _, t := range loaded {
		if _, err := target.Exec(ctx, "ANALYZE "+t.ident()); err != nil {
			return res, fmt.Errorf("dbmask: analyze %s: %w", t.qualified(), err)
		}
	}
	return res, nil
}

func loadedTables(plan *Plan) []TablePlan {
	var out []TablePlan
	for _, t := range plan.Tables {
		if t.Rows != RowsNone {
			out = append(out, t)
		}
	}
	return out
}

// checkTarget refuses a target that lacks a planned table or column, or holds
// rows in a table the plan loads.
func checkTarget(ctx context.Context, target *pgx.Conn, plan *Plan) error {
	for _, t := range loadedTables(plan) {
		rows, err := target.Query(ctx, `
			SELECT column_name FROM information_schema.columns
			WHERE table_schema = $1 AND table_name = $2`, t.Schema, t.Name)
		if err != nil {
			return fmt.Errorf("dbmask: read the target's columns of %s: %w", t.qualified(), err)
		}
		have, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return fmt.Errorf("dbmask: read the target's columns of %s: %w", t.qualified(), err)
		}
		if len(have) == 0 {
			return fmt.Errorf("dbmask: the target has no table %s — apply the source's migrations to the target first", t.qualified())
		}
		for _, c := range t.Columns {
			if !contains(have, c.Name) {
				return fmt.Errorf("dbmask: the target's %s has no column %s — apply the source's migrations to the target first", t.qualified(), c.Name)
			}
		}
		var nonEmpty bool
		if err := target.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+t.ident()+")").Scan(&nonEmpty); err != nil {
			return fmt.Errorf("dbmask: check the target's %s is empty: %w", t.qualified(), err)
		}
		if nonEmpty {
			return fmt.Errorf("%w: %s — a masked copy is built into a new, empty database, never over one (rows a migration inserts are kept by giving the table rows = none)",
				ErrTargetNotEmpty, t.qualified())
		}
	}
	return nil
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}

// selectSQL is the source query of one table: kept columns as stored,
// nulled columns as NULL (never read), masked array columns as json so their
// elements can be masked, all over the table's Keep predicate.
func selectSQL(t TablePlan) string {
	exprs := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		col := "t0." + pgx.Identifier{c.Name}.Sanitize()
		switch {
		case c.Strategy == StrategyNull:
			exprs[i] = "NULL"
		case c.Strategy != StrategyKeep && c.Type.Array:
			exprs[i] = "to_jsonb(" + col + ")"
		default:
			exprs[i] = col
		}
	}
	q := fmt.Sprintf("SELECT %s FROM %s AS t0", strings.Join(exprs, ", "), t.ident())
	if t.Keep != "" {
		q += " WHERE " + t.Keep
	}
	return q
}

func columnList(t TablePlan) string {
	names := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		names[i] = pgx.Identifier{c.Name}.Sanitize()
	}
	return strings.Join(names, ", ")
}

// copyTable streams one table: COPY out of the source, masked here, COPY
// into the target. Values travel in postgres's text format, so every type
// round-trips exactly as postgres prints it.
func copyTable(ctx context.Context, source, target *pgx.Conn, m *Masker, t TablePlan) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	outR, outW := io.Pipe()
	inR, inW := io.Pipe()
	srcDone := make(chan error, 1)
	go func() {
		_, err := source.PgConn().CopyTo(ctx, outW, "COPY ("+selectSQL(t)+") TO STDOUT")
		_ = outW.CloseWithError(err)
		srcDone <- err
	}()
	maskDone := make(chan error, 1)
	go func() {
		err := maskStream(outR, inW, m, t)
		if err != nil {
			_ = outR.CloseWithError(err)
		}
		_ = inW.CloseWithError(err)
		maskDone <- err
	}()
	tag, copyErr := target.PgConn().CopyFrom(ctx, inR, "COPY "+t.ident()+" ("+columnList(t)+") FROM STDIN")
	if copyErr != nil {
		_ = inR.CloseWithError(copyErr)
		cancel()
	}
	srcErr, maskErr := <-srcDone, <-maskDone
	// The first failure closes the pipes, and the other stages report it (or
	// a closed pipe) in turn. The masking stage sits between the two, so its
	// error is the root cause whenever it has one.
	switch {
	case maskErr != nil && !errors.Is(maskErr, io.ErrClosedPipe):
		return 0, maskErr
	case srcErr != nil && !errors.Is(srcErr, io.ErrClosedPipe) && !errors.Is(srcErr, context.Canceled):
		return 0, fmt.Errorf("read the source: %w", srcErr)
	case copyErr != nil:
		return 0, fmt.Errorf("write the target: %w", copyErr)
	}
	return tag.RowsAffected(), nil
}

// maskStream reads COPY text rows from r, masks each field by its column's
// strategy, and writes the rows to w.
func maskStream(r io.Reader, w io.Writer, m *Masker, t TablePlan) error {
	br := bufio.NewReaderSize(r, 64<<10)
	bw := bufio.NewWriterSize(w, 64<<10)
	fields := make([]copyField, len(t.Columns))
	for {
		line, err := br.ReadString('\n')
		if err == io.EOF && line == "" {
			break
		}
		if err != nil && err != io.EOF {
			return err
		}
		line = strings.TrimSuffix(line, "\n")
		raw := strings.Split(line, "\t")
		if len(raw) != len(t.Columns) {
			return fmt.Errorf("a COPY row has %d fields, want %d", len(raw), len(t.Columns))
		}
		for i, c := range t.Columns {
			f := decodeCopyField(raw[i])
			if !f.null && c.Strategy != StrategyKeep && c.Strategy != StrategyNull {
				v, err := maskValue(m, c, f.value)
				if err != nil {
					return fmt.Errorf("mask column %s: %w", c.Name, err)
				}
				f.value = v
			}
			fields[i] = f
		}
		for i, f := range fields {
			if i > 0 {
				_ = bw.WriteByte('\t')
			}
			_, _ = bw.WriteString(encodeCopyField(f))
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
		if err == io.EOF {
			break
		}
	}
	return bw.Flush()
}

// maskValue masks one non-NULL value; an array column's value arrives as
// json (selectSQL) and leaves as an array literal.
func maskValue(m *Masker, c ColumnPlan, v string) (string, error) {
	if !c.Type.Array {
		return m.Mask(c.Strategy, c.field(), v)
	}
	var elems any
	dec := json.NewDecoder(strings.NewReader(v))
	dec.UseNumber()
	if err := dec.Decode(&elems); err != nil {
		return "", fmt.Errorf("read an array as json: %w", err)
	}
	elem := c.field()
	elem.Type.Array = false
	elem.Unique = false
	var b strings.Builder
	if err := writeArrayLiteral(&b, elems, func(s string) (string, error) { return m.Mask(c.Strategy, elem, s) }); err != nil {
		return "", err
	}
	return b.String(), nil
}

// writeArrayLiteral writes a json array (possibly nested) as a postgres array
// literal, masking every non-null scalar element.
func writeArrayLiteral(b *strings.Builder, v any, mask func(string) (string, error)) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("NULL")
	case []any:
		b.WriteByte('{')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeArrayLiteral(b, e, mask); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case string:
		s, err := mask(x)
		if err != nil {
			return err
		}
		b.WriteByte('"')
		for _, r := range s {
			if r == '"' || r == '\\' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		b.WriteByte('"')
	default:
		out, err := json.Marshal(x)
		if err != nil {
			return err
		}
		return writeArrayLiteral(b, string(out), mask)
	}
	return nil
}

// copyField is one field of a COPY text row.
type copyField struct {
	value string
	null  bool
}

// decodeCopyField undoes COPY's text-format escaping. `\N` is NULL.
func decodeCopyField(s string) copyField {
	if s == `\N` {
		return copyField{null: true}
	}
	if !strings.Contains(s, `\`) {
		return copyField{value: s}
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 == len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch d := s[i]; d {
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case 'x':
			n, v := 0, 0
			for n < 2 && i+1 < len(s) && isHex(s[i+1]) {
				i++
				v = v*16 + hexVal(s[i])
				n++
			}
			if n == 0 {
				b.WriteByte('x')
			} else {
				b.WriteByte(byte(v))
			}
		default:
			if d >= '0' && d <= '7' {
				v := int(d - '0')
				for n := 1; n < 3 && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '7'; n++ {
					i++
					v = v*8 + int(s[i]-'0')
				}
				b.WriteByte(byte(v))
			} else {
				b.WriteByte(d)
			}
		}
	}
	return copyField{value: b.String()}
}

// encodeCopyField escapes a field for COPY's text format.
func encodeCopyField(f copyField) string {
	if f.null {
		return `\N`
	}
	if !strings.ContainsAny(f.value, "\\\t\n\r\b\f\v") {
		return f.value
	}
	var b strings.Builder
	for i := 0; i < len(f.value); i++ {
		switch c := f.value[i]; c {
		case '\\':
			b.WriteString(`\\`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\v':
			b.WriteString(`\v`)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	}
	return int(c-'A') + 10
}

// advanceSequences moves each sequence feeding a column of t (serial,
// identity, or an owned DEFAULT nextval) past the largest copied value, so the
// copy's next insert gets a new key.
func advanceSequences(ctx context.Context, target *pgx.Conn, t TablePlan) error {
	for _, c := range t.Columns {
		if c.Type.Class != ClassInt || c.Type.Array {
			continue
		}
		var seq *string
		if err := target.QueryRow(ctx, "SELECT pg_get_serial_sequence($1, $2)", t.ident(), c.Name).Scan(&seq); err != nil {
			return fmt.Errorf("dbmask: find the sequence of %s.%s: %w", t.qualified(), c.Name, err)
		}
		if seq == nil {
			continue
		}
		col := pgx.Identifier{c.Name}.Sanitize()
		q := fmt.Sprintf("SELECT setval($1::regclass, GREATEST((SELECT max(%s) FROM %s), 1), (SELECT max(%s) FROM %s) IS NOT NULL)", col, t.ident(), col, t.ident())
		if _, err := target.Exec(ctx, q, *seq); err != nil {
			return fmt.Errorf("dbmask: advance the sequence of %s.%s: %w", t.qualified(), c.Name, err)
		}
	}
	return nil
}
