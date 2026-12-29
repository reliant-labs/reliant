package v1alpha1

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func withTables(tables map[string]TableMasking) *DatabaseBranching {
	return &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}}}, Masking: &DatabaseMasking{Tables: tables}}
}

func TestManagedDatabaseBranchingValidate(t *testing.T) {
	masked := func(g ...DatabaseBranchGrant) *DatabaseBranching {
		return &DatabaseBranching{Allow: g, Masking: &DatabaseMasking{}}
	}
	cases := map[string]struct {
		spec ManagedDatabaseSpec
		want string // "" = valid
	}{
		"branch default form":     {ManagedDatabaseSpec{BranchFrom: &DatabaseBranchFrom{Environment: "prod"}}, ""},
		"branch full at a point":  {ManagedDatabaseSpec{BranchFrom: &DatabaseBranchFrom{Environment: "prod", Form: DatabaseBranchFull, PointInTime: "2026-12-01T00:00:00Z"}}, ""},
		"branch schema of other":  {ManagedDatabaseSpec{BranchFrom: &DatabaseBranchFrom{Environment: "prod", Database: "shop", Form: DatabaseBranchSchema}}, ""},
		"branch bad env":          {ManagedDatabaseSpec{BranchFrom: &DatabaseBranchFrom{Environment: "Prod_1"}}, `branchFrom.environment "Prod_1" must name an env`},
		"branch bad database":     {ManagedDatabaseSpec{BranchFrom: &DatabaseBranchFrom{Environment: "prod", Database: "Shop"}}, "branchFrom.database"},
		"branch unknown form":     {ManagedDatabaseSpec{BranchFrom: &DatabaseBranchFrom{Environment: "prod", Form: "anonymized"}}, `branchFrom.form "anonymized"`},
		"branch masked at point":  {ManagedDatabaseSpec{BranchFrom: &DatabaseBranchFrom{Environment: "prod", PointInTime: "2026-12-01T00:00:00Z"}}, "pointInTime applies to form full only"},
		"branch point unparsed":   {ManagedDatabaseSpec{BranchFrom: &DatabaseBranchFrom{Environment: "prod", Form: DatabaseBranchFull, PointInTime: "yesterday"}}, "must be an RFC3339 timestamp"},
		"branch and restore":      {ManagedDatabaseSpec{Restore: &DatabaseRestore{SourceDatabase: "shop"}, BranchFrom: &DatabaseBranchFrom{Environment: "prod"}}, "restore and branchFrom are both declared"},
		"offer masked to preview": {ManagedDatabaseSpec{Branching: masked(DatabaseBranchGrant{PreviewsOf: []string{"preview"}})}, ""},
		"offer full to an env":    {ManagedDatabaseSpec{Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"prod-debug"}, Forms: []DatabaseBranchForm{DatabaseBranchFull}}}}}, ""},
		"offer full to preview":   {ManagedDatabaseSpec{Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{PreviewsOf: []string{"preview"}, Forms: []DatabaseBranchForm{DatabaseBranchFull}}}}}, "full (unmasked) cannot be granted to previews"},
		"offer to nobody":         {ManagedDatabaseSpec{Branching: masked(DatabaseBranchGrant{})}, "names no env and no preview template"},
		"offer nothing":           {ManagedDatabaseSpec{Branching: &DatabaseBranching{}}, "branching.allow is empty"},
		"masked without masking":  {ManagedDatabaseSpec{Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}}}}}, "offers masked but declares no masking"},
		"refresh 1h":              {ManagedDatabaseSpec{Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}}}, Masking: &DatabaseMasking{}, RefreshEvery: "1h"}}, ""},
		"refresh 168h":            {ManagedDatabaseSpec{Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}}}, Masking: &DatabaseMasking{}, RefreshEvery: "168h"}}, ""},
		"refresh 169h":            {ManagedDatabaseSpec{Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}}}, Masking: &DatabaseMasking{}, RefreshEvery: "169h"}}, `refreshEvery "169h" must be whole hours from 1h to 168h`},
		"refresh minutes":         {ManagedDatabaseSpec{Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}}}, Masking: &DatabaseMasking{}, RefreshEvery: "90m"}}, "must be whole hours"},
		"masking unknown rule":    {ManagedDatabaseSpec{Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}}}, Masking: &DatabaseMasking{Unclassified: "drop"}}}, `unclassified "drop"`},
		"masking where with none": {ManagedDatabaseSpec{Branching: withTables(map[string]TableMasking{"audit": {Rows: TableRowsNone, Where: "id > 1"}})}, `where subsets rows, and rows = "none" keeps none`},
		"masking bad strategy":    {ManagedDatabaseSpec{Branching: withTables(map[string]TableMasking{"users": {Columns: map[string]MaskStrategy{"email": "scramble"}}})}, `columns.email: strategy "scramble"`},
		"masking two statements":  {ManagedDatabaseSpec{Branching: withTables(map[string]TableMasking{"users": {Where: "true; drop table users"}})}, "without ';'"},
		"masking table override":  {ManagedDatabaseSpec{Branching: withTables(map[string]TableMasking{"public.users": {Where: "id < 100", Columns: map[string]MaskStrategy{"bio": "redact"}}})}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := c.spec.Validate()
			if c.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Validate() = %v, want it to contain %q", err, c.want)
			}
		})
	}
}

func TestManagedDatabaseBranchingFeaturesAndDefaults(t *testing.T) {
	spec := ManagedDatabaseSpec{
		BranchFrom: &DatabaseBranchFrom{Environment: "prod"},
		Branching:  &DatabaseBranching{Allow: []DatabaseBranchGrant{{PreviewsOf: []string{"preview"}}}, Masking: &DatabaseMasking{}},
	}
	want := []DatabaseFeature{DatabaseFeatureBranchFrom, DatabaseFeatureBranchFromMasked, DatabaseFeatureBranching, DatabaseFeatureBranchingMasked}
	if got := spec.Features(); !reflect.DeepEqual(got, want) {
		t.Errorf("Features() = %v, want %v", got, want)
	}
	schemaOnly := ManagedDatabaseSpec{
		BranchFrom: &DatabaseBranchFrom{Environment: "prod", Form: DatabaseBranchSchema},
		Branching:  &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}, Forms: []DatabaseBranchForm{DatabaseBranchSchema}}}},
	}
	if got := schemaOnly.Features(); !reflect.DeepEqual(got, []DatabaseFeature{DatabaseFeatureBranchFrom, DatabaseFeatureBranching}) {
		t.Errorf("a schema-only branch and offer need no masking capability: %v", got)
	}

	d := spec.WithDefaults()
	if d.BranchFrom.Form != DatabaseBranchMasked || d.Branching.RefreshEvery != "24h" || d.Branching.Masking.Unclassified != MaskingUnclassifiedMask {
		t.Errorf("defaults = %+v / %+v", d.BranchFrom, d.Branching)
	}
	if !reflect.DeepEqual(d.Branching.Allow[0].Forms, []DatabaseBranchForm{DatabaseBranchMasked}) {
		t.Errorf("a grant's forms default to [masked], got %v", d.Branching.Allow[0].Forms)
	}
	if spec.Branching.Allow[0].Forms != nil {
		t.Error("WithDefaults mutated its input")
	}
	if iv := d.Branching.RefreshInterval(); iv != 24*time.Hour {
		t.Errorf("RefreshInterval = %v", iv)
	}
	if got := (DatabaseBranchFrom{Environment: "prod"}).SourceDatabase("shop"); got != "shop" {
		t.Errorf("SourceDatabase defaults to the database's own name, got %q", got)
	}
}

func TestDatabaseBranchingGrants(t *testing.T) {
	b := DatabaseBranching{Allow: []DatabaseBranchGrant{
		{PreviewsOf: []string{"preview"}},
		{Environments: []string{"staging"}, Forms: []DatabaseBranchForm{DatabaseBranchMasked, DatabaseBranchSchema}},
		{Environments: []string{"prod-debug"}, Forms: []DatabaseBranchForm{DatabaseBranchFull}},
	}}
	for _, c := range []struct {
		env, previewOf string
		form           DatabaseBranchForm
		want           bool
	}{
		{"preview-pr-3", "preview", DatabaseBranchMasked, true},
		{"preview-pr-3", "preview", DatabaseBranchSchema, false},
		{"preview-pr-3", "preview", DatabaseBranchFull, false},
		{"preview-pr-3", "other", DatabaseBranchMasked, false},
		{"preview", "", DatabaseBranchMasked, false}, // the template env itself is not a preview instance
		{"staging", "", DatabaseBranchSchema, true},
		{"staging", "", DatabaseBranchFull, false},
		{"prod-debug", "", DatabaseBranchFull, true},
		{"prod-debug", "prod-debug", DatabaseBranchFull, false}, // a preview never gets full
	} {
		if got := b.Grants(c.env, c.previewOf, c.form); got != c.want {
			t.Errorf("Grants(%q, %q, %s) = %v, want %v", c.env, c.previewOf, c.form, got, c.want)
		}
	}
}
