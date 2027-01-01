package activity

import (
	"strings"
	"testing"
)

// The free text reaches the database only as an argument, with LIKE's
// metacharacters escaped; the statement holds placeholders alone.
func TestSearchWhere_ParameterisesQuery(t *testing.T) {
	const q = ` 50%_off\'; DROP TABLE x; -- `
	where, args := filterWhere(Filter{Scope: "s", Query: q, Verbs: []string{"a"}, TargetKinds: []string{"b"}})
	sql := strings.Join(where, " AND ")
	if strings.Contains(sql, "DROP") || strings.Contains(sql, "50%") {
		t.Errorf("user text reached the statement: %s", sql)
	}
	if want := `%50\%\_off\\'; DROP TABLE x; --%`; args[len(args)-1] != want {
		t.Errorf("query arg = %q, want %q", args[len(args)-1], want)
	}
	// One placeholder serves every column of the match.
	if n := strings.Count(where[len(where)-1], "$4"); n != len(queryColumns)+2 {
		t.Errorf("query condition uses $4 %d times, want %d: %s", n, len(queryColumns)+2, where[len(where)-1])
	}
	if !strings.Contains(sql, "verb = ANY($2)") || !strings.Contains(sql, "target_kind = ANY($3)") {
		t.Errorf("multi-value filters missing: %s", sql)
	}
}
