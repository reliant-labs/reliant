package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// The source database's branching and a target's branchFrom reach the release
// shape through the seam `forge env shape` uses, with KCL's defaults resolved
// the way Go resolves them: the control plane admits a branch from this
// record, so a default the author never saw must not differ from the one it
// enforces.
func TestDatabaseBranchesProjectIntoTheShape(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"dbbranch\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k": `import forge

output = forge.render(forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    databases = [
        forge.ManagedDatabase {name = "shop", runtime = forge.OnHosted {}, spec = {
            backup = {}
            branching = {
                allow = [{previewsOf = ["preview"]}, {environments = ["staging"], forms = ["schema"]}]
                masking = {tables = {users = {columns = {bio = "redact"}}}}
            }
        }}
        forge.ManagedDatabase {name = "copy", runtime = forge.OnHosted {}, spec = {branchFrom = {environment = "prod", database = "shop"}}}
        forge.ManagedDatabase {name = "plain", runtime = forge.OnHosted {}}
    ]
})
`,
	}
	for f, c := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	e, err := parseKCLEntities(out)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, d := range e.Databases {
		if err := d.Spec.Validate(); err != nil {
			t.Errorf("database %s: the rendered spec fails Go's Validate: %v", d.Name, err)
		}
	}

	s := release.Shape{Kind: release.EnvSelfManaged, Databases: shapeDatabasesOf(e)}.Canonical()
	if err := s.Validate(); err != nil {
		t.Fatalf("shape: %v", err)
	}
	if len(s.Databases) != 2 {
		t.Fatalf("databases = %+v, want shop and copy (plain declares nothing)", s.Databases)
	}
	want := &release.ShapeDatabaseBranching{
		RefreshHours: 24,
		// Canonical order: by environments, then previews_of, then forms.
		Allow: []release.ShapeDatabaseBranchGrant{
			{Environments: []string{"staging"}, Forms: []string{"schema"}},
			{PreviewsOf: []string{"preview"}, Forms: []string{"masked"}},
		},
		Masking: &release.ShapeDatabaseMasking{Unclassified: "mask", Tables: map[string]release.ShapeTableMasking{
			"users": {Rows: "all", Columns: map[string]string{"bio": "redact"}},
		}},
	}
	if got := s.DatabaseBranchingFor("shop"); !reflect.DeepEqual(got, want) {
		t.Errorf("shop branching = %+v\nwant %+v", got, want)
	}
	if got := s.DatabaseBranchFromFor("copy"); !reflect.DeepEqual(got, &release.ShapeDatabaseBranchFrom{Environment: "prod", Database: "shop", Form: "masked"}) {
		t.Errorf("copy branch_from = %+v", got)
	}
	if !s.DatabaseBranchingFor("shop").Grants("preview-pr-3", "preview", "masked") {
		t.Error("the recorded offer does not grant a preview of the template a masked branch")
	}
}

// pkg/release restates the spec's closed vocabularies, since it does not
// import pkg/deploy/v1alpha1; the two must not drift.
func TestShapeBranchVocabulariesMatchTheSpec(t *testing.T) {
	str := func(xs []deployv1alpha1.DatabaseBranchForm) []string {
		out := make([]string, len(xs))
		for i, x := range xs {
			out[i] = string(x)
		}
		return out
	}
	if !slices.Equal(release.ShapeBranchForms, str(deployv1alpha1.DatabaseBranchForms)) {
		t.Errorf("forms: shape %v, spec %v", release.ShapeBranchForms, deployv1alpha1.DatabaseBranchForms)
	}
	var strategies []string
	for _, s := range deployv1alpha1.MaskStrategies {
		strategies = append(strategies, string(s))
	}
	if !slices.Equal(release.ShapeMaskStrategies, strategies) {
		t.Errorf("strategies: shape %v, spec %v", release.ShapeMaskStrategies, strategies)
	}
	if !slices.Equal(release.ShapeMaskingUnclassified, []string{string(deployv1alpha1.MaskingUnclassifiedMask), string(deployv1alpha1.MaskingUnclassifiedCopy), string(deployv1alpha1.MaskingUnclassifiedRefuse)}) {
		t.Errorf("unclassified: %v", release.ShapeMaskingUnclassified)
	}
	if !slices.Equal(release.ShapeTableMaskingRows, []string{string(deployv1alpha1.TableRowsAll), string(deployv1alpha1.TableRowsNone)}) {
		t.Errorf("rows: %v", release.ShapeTableMaskingRows)
	}
	if release.MinBranchRefreshHours != deployv1alpha1.MinBranchRefreshHours || release.MaxBranchRefreshHours != deployv1alpha1.MaxBranchRefreshHours {
		t.Error("refresh bounds differ between the shape and the spec")
	}
}
