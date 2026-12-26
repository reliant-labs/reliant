package phantom

// ── Look-alikes: written only through an alias of the struct ────────────────
//
// The real internal/cli.deliveryObject shape: `type deliverySecret =
// deliveryObject`, and the one production write spelled deliverySecret{…}. An
// alias is the same type, so a write through it is a write of the struct's
// field.
type record struct {
	// OK: written by NewRow's literal, spelled with the alias.
	id string
	// OK: written through a pointer that an alias names.
	size int
	// WANT phantom-field: read through the alias, written nowhere.
	owner string
}

type (
	row    = record
	rowPtr = *record
)

type table struct {
	// OK: embedded under its alias, and written through the promoted size.
	row
}

// NewRow writes id.
func NewRow(id string) record { return row{id: id} }

func resize(r rowPtr, n int) { r.size = n }

// Describe reads every field, owner through the alias.
func Describe(r row) (string, int, string) {
	resize(&r, 1)
	return r.id, r.size, r.owner
}

// Grow writes table.row by promotion and reads it wholesale.
func Grow(n int) record {
	var t table
	t.size = n
	return t.row
}
