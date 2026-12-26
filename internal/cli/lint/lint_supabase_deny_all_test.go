package lint

import (
	"testing"

	"github.com/reliant-labs/forge/internal/supabaseimport"
)

// An imported deny-all table must not acquire an exemption that lets
// authenticated generated CRUD pass ownership lint without intervention.
func TestCRUDOwnership_SupabaseDenyAllRequiresIntervention(t *testing.T) {
	cat := &supabaseimport.Catalog{Tables: []supabaseimport.Table{{Schema: "public", Name: "projects", RLS: true}}}
	access := supabaseimport.TranslateRowAccess(cat)
	migrations := map[string]string{
		"0001_import.up.sql": projectsBirthSQL,
		"0002_access.up.sql": supabaseimport.RowAccessMigration(access, cat),
	}
	fs := ownershipFindings(t, migrations, allGenerated, projectService())
	if len(fs) != 1 || fs[0].Table != "projects" || fs[0].severity() != lintSevError {
		t.Fatalf("deny-all import must flag authenticated client CRUD: %+v", fs)
	}
	if notes := ownershipOptOuts(t, migrations, allGenerated, projectService()); len(notes) != 0 {
		t.Fatalf("deny-all import exempted client CRUD: %+v", notes)
	}
}
