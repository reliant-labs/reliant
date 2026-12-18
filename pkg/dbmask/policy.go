package dbmask

import (
	"fmt"
	"slices"
	"strings"
)

// Strategy is how one column's values are written into the masked copy.
type Strategy string

// The strategies. Every one but StrategyKeep and StrategyNull derives its
// output from a keyed HMAC of the input, so it is deterministic within one
// copy (see the package doc).
const (
	// StrategyKeep copies the value verbatim.
	StrategyKeep Strategy = "keep"
	// StrategyNull writes NULL. Refused on a NOT NULL column.
	StrategyNull Strategy = "null"
	// StrategyHash writes a keyed hash of the value in the column's own type:
	// hex text, bytes of the same length, a uuid, an integer in range, an IP.
	StrategyHash Strategy = "hash"
	// StrategyRedact writes a constant: "[redacted]" for text, an empty
	// value for bytea and tsvector, `{}` for json. Refused on a unique column.
	StrategyRedact Strategy = "redact"
	// StrategyEmail writes `first.last.<hex>@example.com`.
	StrategyEmail Strategy = "email"
	// StrategyName writes a fake person's name with as many words as the
	// input, up to two.
	StrategyName Strategy = "name"
	// StrategyPhone replaces every digit, keeping punctuation and length.
	StrategyPhone Strategy = "phone"
	// StrategyAddress writes a fake street address, with a city line when the
	// input has one.
	StrategyAddress Strategy = "address"
	// StrategyText writes filler words about as long as the input.
	StrategyText Strategy = "text"
	// StrategyJSONRedact keeps a json document's keys and structure and
	// replaces every string with filler of the same length and every number
	// with 0. Booleans and nulls are kept.
	StrategyJSONRedact Strategy = "json-redact"
	// StrategyIP writes an address from a private range in the input's
	// family (10.0.0.0/8 or fd00::/8), keeping a prefix length.
	StrategyIP Strategy = "ip"
)

// Strategies is every strategy, in documentation order. It is the closed set
// the KCL `TableMasking.columns` values are checked against.
var Strategies = []Strategy{
	StrategyKeep, StrategyNull, StrategyHash, StrategyRedact, StrategyEmail, StrategyName,
	StrategyPhone, StrategyAddress, StrategyText, StrategyJSONRedact, StrategyIP,
}

// Unclassified is what happens to a text-like column nothing classifies.
type Unclassified string

const (
	// UnclassifiedMask masks it with its type's default strategy (text for
	// text, json-redact for json, hash for bytea, ip for inet). The default.
	UnclassifiedMask Unclassified = "mask"
	// UnclassifiedCopy copies it verbatim.
	UnclassifiedCopy Unclassified = "copy"
	// UnclassifiedRefuse refuses to plan while any remains: every text-like
	// column must be classified by a marker or the policy.
	UnclassifiedRefuse Unclassified = "refuse"
)

// Rows is which of a table's rows the copy keeps.
type Rows string

const (
	// RowsAll keeps every row, or the rows a TablePolicy.Where selects. The
	// default.
	RowsAll Rows = "all"
	// RowsNone keeps no row: the table is copied as schema only.
	RowsNone Rows = "none"
)

// Policy is the data owner's masking declaration for one database, on top of
// the classification its migrations carry. The zero value is the default:
// mask every unclassified text-like column, keep every row.
type Policy struct {
	// Unclassified is the rule for a text-like column no marker and no
	// override classifies. "" is UnclassifiedMask.
	Unclassified Unclassified
	// Tables overrides per table, keyed by table name (bare, or
	// schema-qualified when two schemas hold the same name).
	Tables map[string]TablePolicy
}

// TablePolicy is one table's override.
type TablePolicy struct {
	// Rows is RowsAll ("" too) or RowsNone.
	Rows Rows
	// Where is a SQL predicate over the table's own columns selecting the
	// rows to keep, evaluated on the source in the copy's read-only snapshot.
	// The rows other kept rows reference through a foreign key are kept too,
	// whatever it says, so the copy's references hold. "" keeps every row.
	Where string
	// Columns maps a column to its strategy, beating any marker.
	Columns map[string]Strategy
}

// Validate reports the first problem with the policy that no schema is needed
// to see: an unknown rule, rows value or strategy, or a where on a table that
// keeps no rows.
func (p Policy) Validate() error {
	switch p.Unclassified {
	case "", UnclassifiedMask, UnclassifiedCopy, UnclassifiedRefuse:
	default:
		return fmt.Errorf("masking policy: unclassified %q must be mask, copy or refuse", p.Unclassified)
	}
	for _, name := range sortedKeys(p.Tables) {
		tp := p.Tables[name]
		switch tp.Rows {
		case "", RowsAll, RowsNone:
		default:
			return fmt.Errorf("masking policy: table %s: rows %q must be all or none", name, tp.Rows)
		}
		if tp.Rows == RowsNone && strings.TrimSpace(tp.Where) != "" {
			return fmt.Errorf("masking policy: table %s: where subsets rows, and rows = none keeps none — drop one", name)
		}
		if strings.Contains(tp.Where, ";") {
			return fmt.Errorf("masking policy: table %s: where must be one predicate, without ';'", name)
		}
		for _, col := range sortedKeys(tp.Columns) {
			if s := tp.Columns[col]; !slices.Contains(Strategies, s) {
				return fmt.Errorf("masking policy: column %s.%s: strategy %q is not one of %s", name, col, s, strategyList())
			}
		}
	}
	return nil
}

func (p Policy) unclassified() Unclassified {
	if p.Unclassified == "" {
		return UnclassifiedMask
	}
	return p.Unclassified
}

func strategyList() string {
	names := make([]string, len(Strategies))
	for i, s := range Strategies {
		names[i] = string(s)
	}
	return strings.Join(names, ", ")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
