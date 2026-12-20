package dbmask

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/schemadef"
)

// TypeClass is what a column's postgres type means to masking. It decides the
// default strategy of a column nothing classifies, and which strategies a
// column accepts.
type TypeClass string

// The type classes.
const (
	ClassText    TypeClass = "text"    // text, varchar, char, citext, name
	ClassJSON    TypeClass = "json"    // json, jsonb
	ClassBytes   TypeClass = "bytes"   // bytea
	ClassUUID    TypeClass = "uuid"    // uuid
	ClassInt     TypeClass = "int"     // smallint, integer, bigint
	ClassNumber  TypeClass = "number"  // numeric, real, double precision, money
	ClassBool    TypeClass = "bool"    // boolean
	ClassTime    TypeClass = "time"    // date, time, timestamp, interval
	ClassEnum    TypeClass = "enum"    // a CREATE TYPE … AS ENUM
	ClassNetwork TypeClass = "network" // inet, cidr
	ClassSearch  TypeClass = "search"  // tsvector
	ClassOther   TypeClass = "other"   // anything else: geometric, xml, composite, range, …
)

// ColumnType is a column's type as masking sees it: its class, its postgres
// base type name (a domain is read as the type it is over), and whether the
// column is an array of it.
type ColumnType struct {
	Class TypeClass
	// Name is the postgres name of the base (element) type: "text", "int4",
	// "inet", "order_status".
	Name  string
	Array bool
}

// ColumnRef names one column of one table.
type ColumnRef struct {
	Schema, Table, Column string
}

// Schema is what a plan is built from: the tables of the source (as
// schemadef introspects them) and each column's type. A column missing from
// Types has its type derived from its schemadef declared type, which cannot
// tell an enum from other user types; Inspect fills Types from the catalog.
type Schema struct {
	Tables     []schemadef.Table
	Types      map[ColumnRef]ColumnType
	partitions []partition
}

type partition struct {
	table schemadef.Table
	root  tableKey
}

// Inspect reads the schema of the database q is connected to: every user
// table through schemadef.Introspect, and every column's type class through
// pg_type. It only reads the catalog.
func Inspect(ctx context.Context, q schemadef.Queryer) (Schema, error) {
	tables, err := schemadef.Introspect(q)
	if err != nil {
		return Schema{}, fmt.Errorf("dbmask: introspect: %w", err)
	}
	// Read partition roots through their descendants, never each partition a
	// second time. Policies and masking are resolved on the logical root.
	parts, err := q.QueryContext(ctx, `
		WITH RECURSIVE ancestry AS (
		    SELECT inhrelid AS leaf, inhparent AS parent FROM pg_inherits
		    UNION ALL
		    SELECT a.leaf, i.inhparent FROM ancestry a
		    JOIN pg_inherits i ON i.inhrelid = a.parent
		)
		SELECT n.nspname, c.relname, rn.nspname, r.relname
		FROM ancestry a
		JOIN pg_class c ON c.oid = a.leaf
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_class r ON r.oid = a.parent
		JOIN pg_namespace rn ON rn.oid = r.relnamespace
		WHERE c.relispartition AND NOT r.relispartition`)
	if err != nil {
		return Schema{}, fmt.Errorf("dbmask: read partitions: %w", err)
	}
	partitions := map[tableKey]tableKey{}
	for parts.Next() {
		var k, root tableKey
		if err := parts.Scan(&k.schema, &k.name, &root.schema, &root.name); err != nil {
			_ = parts.Close()
			return Schema{}, fmt.Errorf("dbmask: read partitions: %w", err)
		}
		partitions[k] = root
	}
	partErr := parts.Err()
	_ = parts.Close()
	if partErr != nil {
		return Schema{}, fmt.Errorf("dbmask: read partitions: %w", partErr)
	}
	roots := make([]schemadef.Table, 0, len(tables))
	var descendants []partition
	for _, t := range tables {
		if root, ok := partitions[tableKey{t.Schema, t.Name}]; ok {
			descendants = append(descendants, partition{table: t, root: root})
		} else {
			roots = append(roots, t)
		}
	}
	tables = roots
	rows, err := q.QueryContext(ctx, `
		WITH cols AS (
		    SELECT n.nspname AS sch, c.relname AS tbl, a.attname AS col,
		           t.typcategory = 'A' AS is_array,
		           CASE WHEN t.typcategory = 'A' THEN t.typelem ELSE t.oid END AS eoid
		    FROM pg_attribute a
		    JOIN pg_class c ON c.oid = a.attrelid
		    JOIN pg_namespace n ON n.oid = c.relnamespace
		    JOIN pg_type t ON t.oid = a.atttypid
		    WHERE c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped
		      AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		      AND n.nspname NOT LIKE 'pg_toast%'
		)
		SELECT cols.sch, cols.tbl, cols.col, cols.is_array, b.typname, b.typcategory::text, b.typtype::text
		FROM cols
		JOIN pg_type e ON e.oid = cols.eoid
		JOIN pg_type b ON b.oid = CASE WHEN e.typtype = 'd' THEN e.typbasetype ELSE e.oid END`)
	if err != nil {
		return Schema{}, fmt.Errorf("dbmask: read column types: %w", err)
	}
	defer func() { _ = rows.Close() }()
	types := map[ColumnRef]ColumnType{}
	for rows.Next() {
		var ref ColumnRef
		var array bool
		var name, category, typtype string
		if err := rows.Scan(&ref.Schema, &ref.Table, &ref.Column, &array, &name, &category, &typtype); err != nil {
			return Schema{}, fmt.Errorf("dbmask: read column types: %w", err)
		}
		types[ref] = ColumnType{Class: classifyCatalogType(name, category, typtype), Name: name, Array: array}
	}
	if err := rows.Err(); err != nil {
		return Schema{}, fmt.Errorf("dbmask: read column types: %w", err)
	}
	return Schema{Tables: tables, Types: types, partitions: descendants}, nil
}

// classifyCatalogType maps a base type's pg_type name, category and kind to
// its class.
func classifyCatalogType(name, category, typtype string) TypeClass {
	if typtype == "e" {
		return ClassEnum
	}
	switch name {
	case "json", "jsonb":
		return ClassJSON
	case "bytea":
		return ClassBytes
	case "uuid":
		return ClassUUID
	case "int2", "int4", "int8":
		return ClassInt
	case "inet", "cidr":
		return ClassNetwork
	case "tsvector":
		return ClassSearch
	case "money":
		return ClassNumber
	}
	switch category {
	case "S":
		return ClassText
	case "N":
		return ClassNumber
	case "B":
		return ClassBool
	case "D", "T":
		return ClassTime
	}
	return ClassOther
}

// typeOf is a column's type: the catalog's when Inspect read it, else one
// derived from the declared type.
func (s Schema) typeOf(t schemadef.Table, c schemadef.Column) ColumnType {
	if ct, ok := s.Types[ColumnRef{Schema: t.Schema, Table: t.Name, Column: c.Name}]; ok {
		return ct
	}
	return declaredType(c)
}

// declaredType derives a ColumnType from schemadef's declared type, for a
// schema built without the catalog (a test, or a caller holding only
// []schemadef.Table).
func declaredType(c schemadef.Column) ColumnType {
	decl := strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(c.DeclType), "[]"))
	if p := strings.IndexByte(decl, '('); p >= 0 {
		decl = strings.TrimSpace(decl[:p])
	}
	ct := ColumnType{Name: strings.ToLower(decl), Array: c.IsArray}
	switch {
	case decl == "SMALLINT" || decl == "INT2" || decl == "SMALLSERIAL":
		ct.Class, ct.Name = ClassInt, "int2"
	case decl == "INTEGER" || decl == "INT" || decl == "INT4" || decl == "SERIAL":
		ct.Class, ct.Name = ClassInt, "int4"
	case decl == "BIGINT" || decl == "INT8" || decl == "BIGSERIAL":
		ct.Class, ct.Name = ClassInt, "int8"
	case decl == "UUID":
		ct.Class = ClassUUID
	case decl == "INET" || decl == "CIDR":
		ct.Class = ClassNetwork
	case decl == "TSVECTOR":
		ct.Class = ClassSearch
	case decl == "INTERVAL":
		ct.Class = ClassTime
	case decl == "MONEY":
		ct.Class = ClassNumber
	case !c.TypeKnown:
		ct.Class = ClassOther
	default:
		switch c.Type {
		case schemadef.TypeString:
			ct.Class = ClassText
		case schemadef.TypeInt:
			ct.Class = ClassInt
		case schemadef.TypeFloat:
			ct.Class = ClassNumber
		case schemadef.TypeBool:
			ct.Class = ClassBool
		case schemadef.TypeTime:
			ct.Class = ClassTime
		case schemadef.TypeJSON:
			ct.Class = ClassJSON
		case schemadef.TypeBytes:
			ct.Class = ClassBytes
		default:
			ct.Class = ClassOther
		}
	}
	return ct
}

// maskable reports whether the class can hold personal data that masking
// replaces: text, json, bytes, network addresses and search vectors. Ids,
// numbers, booleans, times and enums are copied unless something says
// otherwise.
func (c TypeClass) maskable() bool {
	switch c {
	case ClassText, ClassJSON, ClassBytes, ClassNetwork, ClassSearch:
		return true
	}
	return false
}

// defaultStrategy is the strategy an unclassified column of the class gets
// under UnclassifiedMask, "" for a class that is copied.
func (c TypeClass) defaultStrategy() Strategy {
	switch c {
	case ClassText:
		return StrategyText
	case ClassJSON:
		return StrategyJSONRedact
	case ClassBytes:
		return StrategyHash
	case ClassNetwork:
		return StrategyIP
	case ClassSearch:
		return StrategyRedact
	}
	return ""
}

// accepts reports whether a column of the class can be written with s.
func (c TypeClass) accepts(s Strategy) bool {
	if s == StrategyKeep || s == StrategyNull {
		return true
	}
	switch c {
	case ClassText:
		return true
	case ClassJSON:
		return s == StrategyRedact || s == StrategyJSONRedact || s == StrategyHash
	case ClassBytes:
		return s == StrategyHash || s == StrategyRedact
	case ClassUUID, ClassInt:
		return s == StrategyHash
	case ClassNetwork:
		return s == StrategyIP || s == StrategyHash
	case ClassSearch:
		return s == StrategyRedact
	}
	return false
}

// acceptedStrategies lists what accepts allows, for an error message.
func (c TypeClass) acceptedStrategies() string {
	var out []string
	for _, s := range Strategies {
		if c.accepts(s) {
			out = append(out, string(s))
		}
	}
	return strings.Join(out, ", ")
}
