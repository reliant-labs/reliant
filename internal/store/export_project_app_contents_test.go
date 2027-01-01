package store

// AppProjectColumn is one entry of appProjectColumns, for the external tests.
type AppProjectColumn struct {
	Name, Keeps, Why string
	InRule           bool
}

// AppProjectColumns is appProjectColumns, each named "table.column".
func AppProjectColumns() []AppProjectColumn {
	out := make([]AppProjectColumn, 0, len(appProjectColumns))
	for _, c := range appProjectColumns {
		out = append(out, AppProjectColumn{Name: c.table + "." + c.column, Keeps: c.keeps, Why: c.why, InRule: c.inRule})
	}
	return out
}
