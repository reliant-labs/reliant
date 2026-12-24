package release

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// DATABASE BRANCHES IN THE SHAPE. A ManagedDatabase may declare that it
// bootstraps as a branch of another env's database (branchFrom), and that it
// offers branches to other envs (branching). Both are recorded on the
// database's ShapeDatabase entry, because the control plane admits a branch by
// reading the SOURCE env's RECORDED branching: a target's main.k can come from
// a pull request, so its own declaration never authorizes a copy.
//
// Decoding the keys is [BundleFeatureDatabaseBranches]. Acting on them is not:
// a control plane advertises [CapabilityBranchesDatabases] and
// [CapabilityMasksDatabaseBranches] by hand, in the change that copies data
// across envs, and forge refuses a declaration on a control plane that does
// not ([BundleReader.CheckManagedDatabaseFeatures]).

// The closed vocabularies of a recorded branch declaration. They are
// pkg/deploy/v1alpha1's values (DatabaseBranchForm, DatabaseMaskingUnclassified,
// TableMaskingRows, MaskStrategy), restated because this package does not
// import the spec types; a test in internal/cli holds the two in step.
var (
	ShapeBranchForms           = []string{"full", "masked", "schema"}
	ShapeMaskingUnclassified   = []string{"mask", "copy", "refuse"}
	ShapeTableMaskingRows      = []string{"all", "none"}
	ShapeMaskStrategies        = []string{"keep", "null", "hash", "redact", "email", "name", "phone", "address", "text", "json-redact", "ip"}
	shapeBranchDefaultForm     = "masked"
	shapeBranchDefaultRefreshH = 24
)

// Bounds of a recorded refresh interval, in hours.
const (
	MinBranchRefreshHours = 1
	MaxBranchRefreshHours = 168
)

// ShapeDatabaseBranchFrom is a database's branchFrom: the env and database it
// bootstraps from, and in which form.
type ShapeDatabaseBranchFrom struct {
	Environment string `json:"environment"`
	// Database is the source database, resolved: the declared one, else the
	// target database's own name.
	Database string `json:"database"`
	// Form is full, masked or schema.
	Form string `json:"form"`
	// PointInTime is the RFC3339 recovery target of a full branch.
	PointInTime string `json:"point_in_time,omitempty"`
}

// ShapeDatabaseBranching is a database's branching: who may branch it, in
// which forms, and how its masked base is built.
type ShapeDatabaseBranching struct {
	Allow []ShapeDatabaseBranchGrant `json:"allow"`
	// Masking is how the masked base is built; set exactly when a grant
	// offers the masked form.
	Masking *ShapeDatabaseMasking `json:"masking,omitempty"`
	// RefreshHours is how often the masked base is rebuilt.
	RefreshHours int `json:"refresh_hours"`
}

// ShapeDatabaseBranchGrant is one offer.
type ShapeDatabaseBranchGrant struct {
	Environments []string `json:"environments,omitempty"`
	PreviewsOf   []string `json:"previews_of,omitempty"`
	Forms        []string `json:"forms"`
}

// ShapeDatabaseMasking is how a masked base is built: the rule for
// unclassified columns and the per-table overrides (forge/pkg/dbmask.Policy).
type ShapeDatabaseMasking struct {
	Unclassified string                       `json:"unclassified"`
	Tables       map[string]ShapeTableMasking `json:"tables,omitempty"`
}

// ShapeTableMasking is one table's override.
type ShapeTableMasking struct {
	Rows    string            `json:"rows"`
	Where   string            `json:"where,omitempty"`
	Columns map[string]string `json:"columns,omitempty"`
}

// Grants reports whether the recorded declaration lets env branch in form:
// env is named by a grant offering form, or env is a preview instance of
// template previewOf ("" for an env that is not a preview) that a grant
// offering form names. A preview is never granted full. This is the control
// plane's admission question; a nil declaration grants nothing.
func (b *ShapeDatabaseBranching) Grants(env, previewOf, form string) bool {
	if b == nil || (previewOf != "" && form == "full") {
		return false
	}
	for _, g := range b.Allow {
		forms := g.Forms
		if len(forms) == 0 {
			forms = []string{shapeBranchDefaultForm}
		}
		if !slices.Contains(forms, form) {
			continue
		}
		if previewOf != "" && slices.Contains(g.PreviewsOf, previewOf) {
			return true
		}
		if previewOf == "" && slices.Contains(g.Environments, env) {
			return true
		}
	}
	return false
}

// DatabaseBranchingFor is the branching the shape records for the named
// database, nil when it offers none.
func (s Shape) DatabaseBranchingFor(database string) *ShapeDatabaseBranching {
	for _, d := range s.Databases {
		if d.Name == database {
			return d.Branching
		}
	}
	return nil
}

// DatabaseBranchFromFor is the branchFrom the shape records for the named
// database, nil when it declares none.
func (s Shape) DatabaseBranchFromFor(database string) *ShapeDatabaseBranchFrom {
	for _, d := range s.Databases {
		if d.Name == database {
			return d.BranchFrom
		}
	}
	return nil
}

var shapeEnvNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func validShapeEnvName(s string) bool { return len(s) <= 63 && shapeEnvNameRE.MatchString(s) }

func (b ShapeDatabaseBranchFrom) validate(database string) error {
	switch {
	case !validShapeEnvName(b.Environment):
		return fmt.Errorf("%w: shape database %q branch_from.environment %q is not an env name", ErrInvalid, database, b.Environment)
	case b.Database != "" && !shapeEnvNameRE.MatchString(b.Database):
		return fmt.Errorf("%w: shape database %q branch_from.database %q is not a database name", ErrInvalid, database, b.Database)
	case b.Form != "" && !slices.Contains(ShapeBranchForms, b.Form):
		return fmt.Errorf("%w: shape database %q branch_from.form %q (expected %s)", ErrInvalid, database, b.Form, strings.Join(ShapeBranchForms, ", "))
	case b.PointInTime != "" && b.Form != "full":
		return fmt.Errorf("%w: shape database %q branch_from.point_in_time is set on a %s branch (full only)", ErrInvalid, database, b.Form)
	}
	return nil
}

func (b ShapeDatabaseBranching) validate(database string) error {
	if len(b.Allow) == 0 {
		return fmt.Errorf("%w: shape database %q branching.allow is empty", ErrInvalid, database)
	}
	masked := false
	for i, g := range b.Allow {
		if len(g.Environments)+len(g.PreviewsOf) == 0 {
			return fmt.Errorf("%w: shape database %q branching.allow[%d] names no env and no preview template", ErrInvalid, database, i)
		}
		for _, e := range slices.Concat(g.Environments, g.PreviewsOf) {
			if !validShapeEnvName(e) {
				return fmt.Errorf("%w: shape database %q branching.allow[%d] names %q, not an env name", ErrInvalid, database, i, e)
			}
		}
		for _, f := range g.Forms {
			if !slices.Contains(ShapeBranchForms, f) {
				return fmt.Errorf("%w: shape database %q branching.allow[%d] form %q (expected %s)", ErrInvalid, database, i, f, strings.Join(ShapeBranchForms, ", "))
			}
		}
		if slices.Contains(g.Forms, "full") && len(g.PreviewsOf) > 0 {
			return fmt.Errorf("%w: shape database %q branching.allow[%d] grants full to previews", ErrInvalid, database, i)
		}
		masked = masked || len(g.Forms) == 0 || slices.Contains(g.Forms, "masked")
	}
	if masked && b.Masking == nil {
		return fmt.Errorf("%w: shape database %q branching offers masked with no masking", ErrInvalid, database)
	}
	if b.RefreshHours != 0 && (b.RefreshHours < MinBranchRefreshHours || b.RefreshHours > MaxBranchRefreshHours) {
		return fmt.Errorf("%w: shape database %q branching.refresh_hours %d (expected %d-%d)", ErrInvalid, database, b.RefreshHours, MinBranchRefreshHours, MaxBranchRefreshHours)
	}
	if m := b.Masking; m != nil {
		if m.Unclassified != "" && !slices.Contains(ShapeMaskingUnclassified, m.Unclassified) {
			return fmt.Errorf("%w: shape database %q branching.masking.unclassified %q (expected %s)", ErrInvalid, database, m.Unclassified, strings.Join(ShapeMaskingUnclassified, ", "))
		}
		for name, t := range m.Tables {
			if t.Rows != "" && !slices.Contains(ShapeTableMaskingRows, t.Rows) {
				return fmt.Errorf("%w: shape database %q branching.masking.tables.%s.rows %q (expected all or none)", ErrInvalid, database, name, t.Rows)
			}
			for col, st := range t.Columns {
				if !slices.Contains(ShapeMaskStrategies, st) {
					return fmt.Errorf("%w: shape database %q branching.masking.tables.%s.columns.%s strategy %q", ErrInvalid, database, name, col, st)
				}
			}
		}
	}
	return nil
}

// validateDatabaseBranchesInPreview refuses a full branch recorded on a
// preview instance: a preview runs a pull request's code.
func (s Shape) validateDatabaseBranchesInPreview() error {
	if s.Preview == nil {
		return nil
	}
	for _, d := range s.Databases {
		if d.BranchFrom != nil && d.BranchFrom.Form == "full" {
			return fmt.Errorf("%w: shape database %q is a full (unmasked) branch on a preview instance", ErrInvalid, d.Name)
		}
	}
	return nil
}

// canonical spells every default out (the source database, the form, the
// refresh interval, the masking rules) and sorts what has no order, so two
// producers that differ only in what they left implicit hash the same.
func (b ShapeDatabaseBranchFrom) canonical(database string) ShapeDatabaseBranchFrom {
	if b.Database == "" {
		b.Database = database
	}
	if b.Form == "" {
		b.Form = shapeBranchDefaultForm
	}
	return b
}

func (b ShapeDatabaseBranching) canonical() ShapeDatabaseBranching {
	out := ShapeDatabaseBranching{RefreshHours: b.RefreshHours}
	if out.RefreshHours == 0 {
		out.RefreshHours = shapeBranchDefaultRefreshH
	}
	for _, g := range b.Allow {
		c := ShapeDatabaseBranchGrant{
			Environments: sortedUniqueStrings(g.Environments),
			PreviewsOf:   sortedUniqueStrings(g.PreviewsOf),
			Forms:        sortedUniqueStrings(g.Forms),
		}
		if len(c.Forms) == 0 {
			c.Forms = []string{shapeBranchDefaultForm}
		}
		out.Allow = append(out.Allow, c)
	}
	key := func(g ShapeDatabaseBranchGrant) string {
		return strings.Join(g.Environments, ",") + "|" + strings.Join(g.PreviewsOf, ",") + "|" + strings.Join(g.Forms, ",")
	}
	sort.SliceStable(out.Allow, func(i, j int) bool { return key(out.Allow[i]) < key(out.Allow[j]) })
	if m := b.Masking; m != nil {
		cm := ShapeDatabaseMasking{Unclassified: m.Unclassified}
		if cm.Unclassified == "" {
			cm.Unclassified = "mask"
		}
		if len(m.Tables) > 0 {
			cm.Tables = make(map[string]ShapeTableMasking, len(m.Tables))
			for name, t := range m.Tables {
				ct := ShapeTableMasking{Rows: t.Rows, Where: strings.TrimSpace(t.Where)}
				if ct.Rows == "" {
					ct.Rows = "all"
				}
				if len(t.Columns) > 0 {
					ct.Columns = make(map[string]string, len(t.Columns))
					for c, st := range t.Columns {
						ct.Columns[c] = st
					}
				}
				cm.Tables[name] = ct
			}
		}
		out.Masking = &cm
	}
	return out
}

func sortedUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// limitDatabaseBranches strips the branch keys for a reader that does not
// decode them, dropping an entry left with nothing to say. It never mutates
// in.
func limitDatabaseBranches(in []ShapeDatabase) []ShapeDatabase {
	var out []ShapeDatabase
	for _, d := range in {
		d.BranchFrom, d.Branching = nil, nil
		if d.Dashboards == nil {
			continue
		}
		out = append(out, d)
	}
	return out
}
