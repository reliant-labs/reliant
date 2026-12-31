package release

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func sourceBranching() *ShapeDatabaseBranching {
	return &ShapeDatabaseBranching{
		Allow: []ShapeDatabaseBranchGrant{
			{Environments: []string{"staging"}, Forms: []string{"schema", "masked"}},
			{PreviewsOf: []string{"preview"}},
			{Environments: []string{"prod-debug"}, Forms: []string{"full"}},
		},
		Masking: &ShapeDatabaseMasking{Tables: map[string]ShapeTableMasking{
			"audit_logs": {Rows: "none"},
			"users":      {Columns: map[string]string{"bio": "text"}},
		}},
	}
}

// Defaults are spelled out and unordered lists sorted, so a producer that
// leaves them implicit and one that writes them out hash the same; a database
// declaring nothing still records nothing.
func TestDatabaseBranchesCanonical(t *testing.T) {
	implicit := shapeWithDatabases(
		ShapeDatabase{Name: "shop", Branching: sourceBranching()},
		ShapeDatabase{Name: "copy", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod"}},
		ShapeDatabase{Name: "plain"},
	).Canonical()
	explicit := shapeWithDatabases(
		ShapeDatabase{Name: "copy", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod", Database: "copy", Form: "masked"}},
		ShapeDatabase{Name: "shop", Branching: &ShapeDatabaseBranching{
			RefreshHours: 24,
			Allow: []ShapeDatabaseBranchGrant{
				{Environments: []string{"prod-debug"}, Forms: []string{"full"}},
				{Environments: []string{"staging"}, Forms: []string{"masked", "schema"}},
				{PreviewsOf: []string{"preview"}, Forms: []string{"masked"}},
			},
			Masking: &ShapeDatabaseMasking{Unclassified: "mask", Tables: map[string]ShapeTableMasking{
				"audit_logs": {Rows: "none"},
				"users":      {Rows: "all", Columns: map[string]string{"bio": "text"}},
			}},
		}},
	).Canonical()
	a, _ := json.Marshal(implicit)
	b, _ := json.Marshal(explicit)
	if string(a) != string(b) {
		t.Fatalf("implicit and explicit declarations canonicalize differently:\n%s\n%s", a, b)
	}
	if len(implicit.Databases) != 2 {
		t.Errorf("a database declaring nothing is recorded: %+v", implicit.Databases)
	}
	bare, _ := json.Marshal(shapeWithDatabases().Canonical())
	plain, _ := json.Marshal(shapeWithDatabases(ShapeDatabase{Name: "plain"}).Canonical())
	if string(bare) != string(plain) || strings.Contains(string(bare), "branch") {
		t.Errorf("a shape with no branch encodes differently from one before the field:\n%s\n%s", bare, plain)
	}
	if err := implicit.Validate(); err != nil {
		t.Errorf("canonical shape does not validate: %v", err)
	}
}

func TestDatabaseBranchesValidate(t *testing.T) {
	grant := func(g ShapeDatabaseBranchGrant) *ShapeDatabaseBranching {
		return &ShapeDatabaseBranching{Allow: []ShapeDatabaseBranchGrant{g}, Masking: &ShapeDatabaseMasking{}}
	}
	for name, tc := range map[string]struct {
		db      ShapeDatabase
		preview bool
		wantErr string
	}{
		"source":               {ShapeDatabase{Name: "a", Branching: sourceBranching()}, false, ""},
		"branch":               {ShapeDatabase{Name: "a", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod", Form: "masked"}}, true, ""},
		"bad env":              {ShapeDatabase{Name: "a", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "Prod"}}, false, "branch_from.environment"},
		"bad form":             {ShapeDatabase{Name: "a", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod", Form: "copy"}}, false, `branch_from.form "copy"`},
		"point on masked":      {ShapeDatabase{Name: "a", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod", Form: "masked", PointInTime: "2026-01-01T00:00:00Z"}}, false, "point_in_time"},
		"full into a preview":  {ShapeDatabase{Name: "a", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod", Form: "full"}}, true, "full (unmasked) branch on a preview instance"},
		"full outside preview": {ShapeDatabase{Name: "a", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod", Form: "full"}}, false, ""},
		"no grant":             {ShapeDatabase{Name: "a", Branching: &ShapeDatabaseBranching{}}, false, "allow is empty"},
		"grant names nobody":   {ShapeDatabase{Name: "a", Branching: grant(ShapeDatabaseBranchGrant{Forms: []string{"masked"}})}, false, "names no env"},
		"full to previews":     {ShapeDatabase{Name: "a", Branching: grant(ShapeDatabaseBranchGrant{PreviewsOf: []string{"preview"}, Forms: []string{"full"}})}, false, "grants full to previews"},
		"masked unmasked":      {ShapeDatabase{Name: "a", Branching: &ShapeDatabaseBranching{Allow: []ShapeDatabaseBranchGrant{{Environments: []string{"staging"}}}}}, false, "offers masked with no masking"},
		"refresh too long":     {ShapeDatabase{Name: "a", Branching: &ShapeDatabaseBranching{Allow: []ShapeDatabaseBranchGrant{{Environments: []string{"s"}, Forms: []string{"schema"}}}, RefreshHours: 169}}, false, "refresh_hours 169"},
		"bad strategy": {ShapeDatabase{Name: "a", Branching: &ShapeDatabaseBranching{Allow: []ShapeDatabaseBranchGrant{{Environments: []string{"s"}}}, Masking: &ShapeDatabaseMasking{Tables: map[string]ShapeTableMasking{
			"users": {Columns: map[string]string{"email": "scramble"}},
		}}}}, false, `strategy "scramble"`},
	} {
		s := shapeWithDatabases(tc.db)
		if tc.preview {
			s.Preview = &ShapePreview{Of: "preview", ExpiresAt: "2026-11-15T12:00:00Z"}
		}
		err := s.Validate()
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.wantErr != "" && (!errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: err = %v, want ErrInvalid naming %q", name, err, tc.wantErr)
		}
	}
}

// The control plane admits a branch from the source's RECORDED branching.
func TestShapeDatabaseBranchingGrants(t *testing.T) {
	s := shapeWithDatabases(ShapeDatabase{Name: "shop", Branching: sourceBranching()}).Canonical()
	b := s.DatabaseBranchingFor("shop")
	for _, c := range []struct {
		env, previewOf, form string
		want                 bool
	}{
		{"preview-pr-3", "preview", "masked", true},
		{"preview-pr-3", "preview", "full", false},
		{"preview-pr-3", "elsewhere", "masked", false},
		{"staging", "", "schema", true},
		{"staging", "", "full", false},
		{"prod-debug", "", "full", true},
		{"prod-debug", "preview", "full", false},
	} {
		if got := b.Grants(c.env, c.previewOf, c.form); got != c.want {
			t.Errorf("Grants(%q, %q, %q) = %v, want %v", c.env, c.previewOf, c.form, got, c.want)
		}
	}
	if s.DatabaseBranchingFor("ledger").Grants("staging", "", "masked") {
		t.Error("a database with no recorded branching granted a branch")
	}
}

// A reader that decodes database dashboards but not branches is sent the
// dashboards and no branch key; an entry with nothing else is dropped. The
// input is never mutated.
func TestDatabaseBranchesLimitedForAnOlderReader(t *testing.T) {
	s := shapeWithDatabases(
		ShapeDatabase{Name: "shop", Dashboards: on(0, 0, 0), Branching: sourceBranching()},
		ShapeDatabase{Name: "copy", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod"}},
	).Canonical()
	before, _ := json.Marshal(s)
	old := (&BundleReader{Features: []string{BundleFeatureDatabaseDashboards}}).LimitShape(s)
	if len(old.Databases) != 1 || old.Databases[0].Name != "shop" || old.Databases[0].Branching != nil || old.Databases[0].Dashboards == nil {
		t.Errorf("an older reader got %+v", old.Databases)
	}
	after, _ := json.Marshal(s)
	if string(before) != string(after) {
		t.Error("LimitShape mutated its input")
	}
	full := (&BundleReader{Features: []string{BundleFeatureDatabaseDashboards, BundleFeatureDatabaseBranches}}).LimitShape(s)
	if len(full.Databases) != 2 || full.DatabaseBranchFromFor("copy") == nil {
		t.Errorf("a reader of branches lost them: %+v", full.Databases)
	}
	if !shapeWithDatabases(ShapeDatabase{Name: "copy", BranchFrom: &ShapeDatabaseBranchFrom{Environment: "prod"}}).HasOptionalParts() {
		t.Error("a shape with a branch claims to need no optional feature")
	}
}
