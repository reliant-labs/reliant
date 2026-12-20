package dbmask

import (
	v1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// PolicyFromSpec is the Policy a ManagedDatabase's declared masking
// (spec.branching.masking) asks for. A nil spec is the default policy: mask
// every unclassified text-like column, keep every row.
func PolicyFromSpec(spec *v1alpha1.DatabaseMasking) Policy {
	if spec == nil {
		return Policy{}
	}
	d := spec.WithDefaults()
	p := Policy{Unclassified: Unclassified(d.Unclassified)}
	if len(d.Tables) > 0 {
		p.Tables = make(map[string]TablePolicy, len(d.Tables))
		for name, t := range d.Tables {
			tp := TablePolicy{Rows: Rows(t.Rows), Where: t.Where}
			if len(t.Columns) > 0 {
				tp.Columns = make(map[string]Strategy, len(t.Columns))
				for c, s := range t.Columns {
					tp.Columns[c] = Strategy(s)
				}
			}
			p.Tables[name] = tp
		}
	}
	return p
}
