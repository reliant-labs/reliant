package v1alpha1

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DATABASE BRANCHING. A preview (or any env) may start with a copy of another
// env's data instead of an empty database. Two declarations meet:
//
//   - the TARGET declares ManagedDatabaseSpec.BranchFrom: which env's database
//     to copy and in which form;
//   - the SOURCE declares ManagedDatabaseSpec.Branching: which envs may copy
//     it, in which forms, and how a masked copy is made.
//
// The source's declaration is the authority, because the target's main.k can
// come from a pull request: a branch the source does not offer is refused by
// the platform, which reads the source's RECORDED declaration (the release
// shape), never the target's. Both are DatabaseFeatures: forge refuses either
// on a platform that does not advertise it, and a cluster you run refuses
// both for now.

// DatabaseBranchForm is what a branch copies.
//
// +kubebuilder:validation:Enum=full;masked;schema
type DatabaseBranchForm string

const (
	// DatabaseBranchFull is every row as the source holds it. Never granted
	// to a preview: a preview runs a pull request's code.
	DatabaseBranchFull DatabaseBranchForm = "full"
	// DatabaseBranchMasked is every row (or the declared subset) with
	// personal data replaced: a copy of the source's masked base, rebuilt on
	// the source's Branching.RefreshEvery. The default.
	DatabaseBranchMasked DatabaseBranchForm = "masked"
	// DatabaseBranchSchema is the source's schema with no rows.
	DatabaseBranchSchema DatabaseBranchForm = "schema"
)

// DatabaseBranchForms is every DatabaseBranchForm.
var DatabaseBranchForms = []DatabaseBranchForm{DatabaseBranchFull, DatabaseBranchMasked, DatabaseBranchSchema}

// DatabaseBranchFrom bootstraps this database as a branch of another
// environment's database, once, at creation (like restore). The source must
// offer this form to this env (DatabaseBranching.allow); the control plane
// checks the source's RECORDED declaration, never this one.
type DatabaseBranchFrom struct {
	// Environment is the source env: another env of the same app.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Environment string `json:"environment"`

	// Database is the source database's name. Default this database's own
	// name.
	// +optional
	// +kubebuilder:validation:MaxLength=40
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Database string `json:"database,omitempty"`

	// Form is what the branch copies. Default masked.
	// +optional
	// +kubebuilder:default=masked
	Form DatabaseBranchForm `json:"form,omitempty"`

	// PointInTime recovers a full branch as of an RFC3339 timestamp instead
	// of the latest point. Form full only: a masked branch is the masked base
	// as of its last refresh.
	// +optional
	PointInTime string `json:"pointInTime,omitempty"`
}

// WithDefaults fills the form.
func (b DatabaseBranchFrom) WithDefaults() DatabaseBranchFrom {
	if b.Form == "" {
		b.Form = DatabaseBranchMasked
	}
	return b
}

// SourceDatabase is the source database's name: Database, or this database's
// own name when Database is unset.
func (b DatabaseBranchFrom) SourceDatabase(self string) string {
	if b.Database != "" {
		return b.Database
	}
	return self
}

// Validate checks a branchFrom declaration.
func (b DatabaseBranchFrom) Validate() error {
	var errs []error
	d := b.WithDefaults()
	if !dnsLabelRE.MatchString(d.Environment) || len(d.Environment) > 63 {
		errs = append(errs, fmt.Errorf("branchFrom.environment %q must name an env: a DNS label of at most 63 characters", b.Environment))
	}
	if d.Database != "" {
		if err := ValidateDatabaseName(d.Database); err != nil {
			errs = append(errs, fmt.Errorf("branchFrom.database: %w", err))
		}
	}
	if !slices.Contains(DatabaseBranchForms, d.Form) {
		errs = append(errs, fmt.Errorf("branchFrom.form %q must be full, masked or schema", b.Form))
	}
	if d.PointInTime != "" {
		if d.Form != DatabaseBranchFull {
			errs = append(errs, fmt.Errorf("branchFrom.pointInTime applies to form full only: a %s branch is the source's masked base as of its last refresh", d.Form))
		} else if _, err := time.Parse(time.RFC3339, d.PointInTime); err != nil {
			errs = append(errs, fmt.Errorf("branchFrom.pointInTime %q must be an RFC3339 timestamp (2026-01-02T15:04:05Z)", d.PointInTime))
		}
	}
	return errors.Join(errs...)
}

// DatabaseBranching is what other environments may branch from this
// database, in which forms, and how a masked copy is made.
type DatabaseBranching struct {
	// Allow lists who may branch, and in which forms. At least one grant.
	// +kubebuilder:validation:MinItems=1
	Allow []DatabaseBranchGrant `json:"allow"`

	// Masking is how the masked base is built. Required when a grant offers
	// the masked form.
	// +optional
	Masking *DatabaseMasking `json:"masking,omitempty"`

	// RefreshEvery is how often the masked base is rebuilt from the source,
	// in whole hours: "1h" to "168h". Default "24h".
	// +optional
	// +kubebuilder:default="24h"
	// +kubebuilder:validation:Pattern=`^[1-9][0-9]*h$`
	RefreshEvery string `json:"refreshEvery,omitempty"`
}

// The bounds of DatabaseBranching.RefreshEvery, in hours.
const (
	DefaultBranchRefreshHours = 24
	MinBranchRefreshHours     = 1
	MaxBranchRefreshHours     = 168
)

var refreshEveryRE = regexp.MustCompile(`^[1-9][0-9]*h$`)

// WithDefaults fills the refresh interval, each grant's forms and the
// masking defaults.
func (b DatabaseBranching) WithDefaults() DatabaseBranching {
	if b.RefreshEvery == "" {
		b.RefreshEvery = strconv.Itoa(DefaultBranchRefreshHours) + "h"
	}
	if len(b.Allow) > 0 {
		allow := make([]DatabaseBranchGrant, len(b.Allow))
		for i, g := range b.Allow {
			allow[i] = g.WithDefaults()
		}
		b.Allow = allow
	}
	if b.Masking != nil {
		m := b.Masking.WithDefaults()
		b.Masking = &m
	}
	return b
}

// RefreshInterval is RefreshEvery as a duration (the default when unset, 0
// when it does not parse; Validate refuses that).
func (b DatabaseBranching) RefreshInterval() time.Duration {
	r := b.WithDefaults().RefreshEvery
	if !refreshEveryRE.MatchString(r) {
		return 0
	}
	h, err := strconv.Atoi(strings.TrimSuffix(r, "h"))
	if err != nil {
		return 0
	}
	return time.Duration(h) * time.Hour
}

// Offers reports whether any grant offers form.
func (b DatabaseBranching) Offers(form DatabaseBranchForm) bool {
	for _, g := range b.WithDefaults().Allow {
		if slices.Contains(g.Forms, form) {
			return true
		}
	}
	return false
}

// Grants reports whether the declaration lets env branch in form: env is
// named by a grant offering form, or env is a preview instance of a template
// (previewOf, "" for an env that is not a preview) a grant offering form
// names in PreviewsOf. A preview is never granted full.
func (b DatabaseBranching) Grants(env, previewOf string, form DatabaseBranchForm) bool {
	if previewOf != "" && form == DatabaseBranchFull {
		return false
	}
	for _, g := range b.WithDefaults().Allow {
		if !slices.Contains(g.Forms, form) {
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

// Validate checks a branching declaration.
func (b DatabaseBranching) Validate() error {
	var errs []error
	d := b.WithDefaults()
	if len(d.Allow) == 0 {
		errs = append(errs, errors.New("branching.allow is empty: list who may branch, or remove the block"))
	}
	for i, g := range d.Allow {
		if err := g.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("branching.allow[%d]: %w", i, err))
		}
	}
	if d.Offers(DatabaseBranchMasked) && d.Masking == nil {
		errs = append(errs, errors.New("branching offers masked but declares no masking: add `masking = {}` (every unclassified text column is masked) or say how"))
	}
	if d.Masking != nil {
		if err := d.Masking.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	if iv := d.RefreshInterval(); iv < MinBranchRefreshHours*time.Hour || iv > MaxBranchRefreshHours*time.Hour {
		errs = append(errs, fmt.Errorf("branching.refreshEvery %q must be whole hours from %dh to %dh", b.RefreshEvery, MinBranchRefreshHours, MaxBranchRefreshHours))
	}
	return errors.Join(errs...)
}

// DatabaseBranchGrant is one offer: the envs, or the previews of templates,
// that may branch, and the forms they may branch in.
type DatabaseBranchGrant struct {
	// Environments are env names that may branch.
	// +optional
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Environments []string `json:"environments,omitempty"`

	// PreviewsOf are preview TEMPLATE env names: any preview instance whose
	// Preview.of is one of them may branch.
	// +optional
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	PreviewsOf []string `json:"previewsOf,omitempty"`

	// Forms are the forms offered. Default [masked].
	// +optional
	// +kubebuilder:default={"masked"}
	Forms []DatabaseBranchForm `json:"forms,omitempty"`
}

// WithDefaults fills the forms.
func (g DatabaseBranchGrant) WithDefaults() DatabaseBranchGrant {
	if len(g.Forms) == 0 {
		g.Forms = []DatabaseBranchForm{DatabaseBranchMasked}
	}
	return g
}

// Validate checks one grant.
func (g DatabaseBranchGrant) Validate() error {
	var errs []error
	d := g.WithDefaults()
	if len(d.Environments)+len(d.PreviewsOf) == 0 {
		errs = append(errs, errors.New("names no env and no preview template: list environments, previewsOf, or both"))
	}
	for _, list := range [][]string{d.Environments, d.PreviewsOf} {
		for _, e := range list {
			if !dnsLabelRE.MatchString(e) || len(e) > 63 {
				errs = append(errs, fmt.Errorf("%q is not an env name: a DNS label of at most 63 characters", e))
			}
		}
	}
	for _, f := range d.Forms {
		if !slices.Contains(DatabaseBranchForms, f) {
			errs = append(errs, fmt.Errorf("form %q must be full, masked or schema", f))
		}
	}
	if slices.Contains(d.Forms, DatabaseBranchFull) && len(d.PreviewsOf) > 0 {
		errs = append(errs, errors.New("full (unmasked) cannot be granted to previews: a preview runs a pull request's code. Grant masked, or name a persistent env in environments"))
	}
	return errors.Join(errs...)
}

// DatabaseMaskingUnclassified is what happens to a text-like column that no
// migration marker (forge:pii, forge:public, forge:secret) and no override
// classifies.
//
// +kubebuilder:validation:Enum=mask;copy;refuse
type DatabaseMaskingUnclassified string

const (
	// MaskingUnclassifiedMask masks it by its type. The default.
	MaskingUnclassifiedMask DatabaseMaskingUnclassified = "mask"
	// MaskingUnclassifiedCopy copies it verbatim.
	MaskingUnclassifiedCopy DatabaseMaskingUnclassified = "copy"
	// MaskingUnclassifiedRefuse refuses to build the masked base while any
	// remains.
	MaskingUnclassifiedRefuse DatabaseMaskingUnclassified = "refuse"
)

// DatabaseMasking is how the masked base is built from this database. Column
// classes come from the migrations' forge:pii / forge:public / forge:secret
// markers; tables overrides them for this database.
type DatabaseMasking struct {
	// Unclassified is the rule for a text-like column nothing classifies.
	// Default mask.
	// +optional
	// +kubebuilder:default=mask
	Unclassified DatabaseMaskingUnclassified `json:"unclassified,omitempty"`

	// Tables overrides per table, keyed by table name.
	// +optional
	Tables map[string]TableMasking `json:"tables,omitempty"`
}

// WithDefaults fills the unclassified rule and each table's rows.
func (m DatabaseMasking) WithDefaults() DatabaseMasking {
	if m.Unclassified == "" {
		m.Unclassified = MaskingUnclassifiedMask
	}
	if len(m.Tables) > 0 {
		tables := make(map[string]TableMasking, len(m.Tables))
		for k, t := range m.Tables {
			tables[k] = t.WithDefaults()
		}
		m.Tables = tables
	}
	return m
}

var maskTableNameRE = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_$]*\.)?[A-Za-z_][A-Za-z0-9_$]*$`)

// Validate checks a masking declaration. Whether the tables and columns exist
// is a question for the schema (forge/pkg/dbmask plans it); this checks what
// needs none.
func (m DatabaseMasking) Validate() error {
	var errs []error
	d := m.WithDefaults()
	switch d.Unclassified {
	case MaskingUnclassifiedMask, MaskingUnclassifiedCopy, MaskingUnclassifiedRefuse:
	default:
		errs = append(errs, fmt.Errorf("branching.masking.unclassified %q must be mask, copy or refuse", m.Unclassified))
	}
	tables := make([]string, 0, len(d.Tables))
	for k := range d.Tables {
		tables = append(tables, k)
	}
	slices.Sort(tables)
	for _, name := range tables {
		if !maskTableNameRE.MatchString(name) {
			errs = append(errs, fmt.Errorf("branching.masking.tables: %q is not a table name (a bare or schema-qualified identifier)", name))
		}
		if err := d.Tables[name].Validate(); err != nil {
			errs = append(errs, fmt.Errorf("branching.masking.tables.%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// TableMaskingRows is which of a table's rows a masked base keeps.
//
// +kubebuilder:validation:Enum=all;none
type TableMaskingRows string

const (
	// TableRowsAll keeps every row, or those Where selects. The default.
	TableRowsAll TableMaskingRows = "all"
	// TableRowsNone keeps no row: the table is copied as schema only.
	TableRowsNone TableMaskingRows = "none"
)

// MaskStrategy is how one column's values are written into a masked base. The
// values are forge/pkg/dbmask's strategies.
//
// +kubebuilder:validation:Enum=keep;null;hash;redact;email;name;phone;address;text;json-redact;ip
type MaskStrategy string

// MaskStrategies is every MaskStrategy, in documentation order. forge/pkg/dbmask
// holds its Strategies to this list.
var MaskStrategies = []MaskStrategy{"keep", "null", "hash", "redact", "email", "name", "phone", "address", "text", "json-redact", "ip"}

// TableMasking overrides one table of a masked base.
type TableMasking struct {
	// Rows is all (the default) or none (schema only).
	// +optional
	// +kubebuilder:default=all
	Rows TableMaskingRows `json:"rows,omitempty"`

	// Where is a SQL predicate over the table's own columns selecting the
	// rows to keep, run read-only on a temporary copy of the source. The rows
	// that kept rows reference are kept too, so references hold.
	// +optional
	// +kubebuilder:validation:MaxLength=4096
	Where string `json:"where,omitempty"`

	// Columns maps a column to its strategy, beating any migration marker.
	// +optional
	Columns map[string]MaskStrategy `json:"columns,omitempty"`
}

// WithDefaults fills the rows.
func (t TableMasking) WithDefaults() TableMasking {
	if t.Rows == "" {
		t.Rows = TableRowsAll
	}
	return t
}

var maskColumnNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]*$`)

// Validate checks one table override.
func (t TableMasking) Validate() error {
	var errs []error
	d := t.WithDefaults()
	if d.Rows != TableRowsAll && d.Rows != TableRowsNone {
		errs = append(errs, fmt.Errorf("rows %q must be all or none", t.Rows))
	}
	if strings.TrimSpace(d.Where) != "" && d.Rows == TableRowsNone {
		errs = append(errs, errors.New(`where subsets rows, and rows = "none" keeps none: drop one`))
	}
	if strings.Contains(d.Where, ";") {
		errs = append(errs, errors.New("where must be one predicate, without ';'"))
	}
	cols := make([]string, 0, len(d.Columns))
	for c := range d.Columns {
		cols = append(cols, c)
	}
	slices.Sort(cols)
	for _, c := range cols {
		if !maskColumnNameRE.MatchString(c) {
			errs = append(errs, fmt.Errorf("columns: %q is not a column name", c))
		}
		if s := d.Columns[c]; !slices.Contains(MaskStrategies, s) {
			errs = append(errs, fmt.Errorf("columns.%s: strategy %q is not one of keep, null, hash, redact, email, name, phone, address, text, json-redact, ip", c, s))
		}
	}
	return errors.Join(errs...)
}
