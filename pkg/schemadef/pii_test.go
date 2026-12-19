package schemadef

import (
	"slices"
	"strings"
	"testing"
)

func TestColumnPII(t *testing.T) {
	for _, tc := range []struct {
		comment  string
		kind     string
		ok       bool
		declared bool
	}{
		{"forge:pii=email", PIIEmail, true, true},
		{"forge:pii", PIIText, true, true},
		{"forge:pii — customers paste anything here", PIIText, true, true},
		{"the login. forge:pii=email forge:immutable", PIIEmail, true, true},
		{"forge:pii=ip", PIIIP, true, true},
		{"forge:pii=json", PIIJSON, true, true},
		{"forge:pii=emial", "", false, true},
		{"forge:pii=email forge:pii=name", "", false, true},
		{"forge:pii=email forge:pii=email", PIIEmail, true, true},
		{"forge:pii-ish", "", false, false},
		{"personal data", "", false, false},
		{"", "", false, false},
	} {
		c := Column{Comment: tc.comment}
		kind, ok := c.PII()
		if kind != tc.kind || ok != tc.ok {
			t.Errorf("PII(%q) = %q, %v; want %q, %v", tc.comment, kind, ok, tc.kind, tc.ok)
		}
		if got := c.DeclaresPII(); got != tc.declared {
			t.Errorf("DeclaresPII(%q) = %v, want %v", tc.comment, got, tc.declared)
		}
	}
}

func TestColumnPublicReason(t *testing.T) {
	for comment, want := range map[string]struct {
		reason   string
		declared bool
	}{
		"forge:public — catalogue text, shown on the storefront": {"catalogue text, shown on the storefront", true},
		"forge:public: the SKU title":                            {"the SKU title", true},
		"forge:public":                                           {"", true},
		"forge:public —   ":                                      {"", true},
		"forge:public forge:immutable":                           {"", true},
		"forge:public — shown publicly forge:immutable":          {"shown publicly", true},
		"forge:publicity":                                        {"", false},
		"public text":                                            {"", false},
	} {
		reason, declared := Column{Comment: comment}.PublicReason()
		if reason != want.reason || declared != want.declared {
			t.Errorf("PublicReason(%q) = %q, %v; want %q, %v", comment, reason, declared, want.reason, want.declared)
		}
	}
}

// Both markers are column vocabulary: the column-markers lint and the
// generate's CheckMarkers accept a valid declaration and name what is wrong
// with an invalid one.
func TestCommentMarkerProblems_PIIAndPublic(t *testing.T) {
	for _, m := range []string{ColumnMarkerPII, ColumnMarkerPublic} {
		if !slices.Contains(KnownColumnMarkers, m) {
			t.Fatalf("%s is not in KnownColumnMarkers", m)
		}
	}
	cases := []struct {
		comment string
		want    []string // substrings, one per problem; nil for none
	}{
		{"forge:pii=email", nil},
		{"forge:pii", nil},
		{"forge:pii=phone forge:immutable", nil},
		{"forge:public — catalogue text", nil},
		{"forge:pii=email forge:secret", nil},
		{"forge:pii=emial", []string{"forge:pii=emial names no kind of personal data"}},
		{"forge:pii=email forge:pii=name", []string{"declared twice"}},
		{"forge:public", []string{"needs a reason"}},
		{"forge:pii=email forge:public — it is fine", []string{"are both declared"}},
		{"forge:secret forge:public — a hash", []string{"a credential is never copied verbatim"}},
		{"forge:pi=email", []string{"did you mean forge:pii?"}},
	}
	for _, c := range cases {
		got := CommentMarkerProblems(SiteColumn, "email", c.comment)
		if len(got) != len(c.want) {
			t.Errorf("%q: got %d problems %+v, want %d", c.comment, len(got), got, len(c.want))
			continue
		}
		for i, w := range c.want {
			if !strings.Contains(got[i].Problem, w) {
				t.Errorf("%q: problem %d = %q, want it to contain %q", c.comment, i, got[i].Problem, w)
			}
		}
	}
	// forge:pii stays a column marker: on a table it does nothing.
	if got := CommentMarkerProblems(SiteTable, "", "forge:pii=email"); len(got) != 1 || !strings.Contains(got[0].Problem, "is a column marker") {
		t.Errorf("forge:pii on a table: %+v, want one 'is a column marker' problem", got)
	}
	// forge:public on a table keeps its table meaning, with no column checks.
	if got := CommentMarkerProblems(SiteTable, "", "forge:public: the pricing page lists every plan"); len(got) != 0 {
		t.Errorf("forge:public on a table: unexpected problems %+v", got)
	}
}

func TestCheckMarkers_PIINamesTheColumn(t *testing.T) {
	err := CheckMarkers([]Table{{
		Name: "users",
		Columns: []Column{
			{Name: "email", Comment: "forge:pii=email"},
			{Name: "bio", Comment: "forge:pii=freetext"},
			{Name: "handle", Comment: "forge:public"},
		},
	}})
	if err == nil {
		t.Fatal("CheckMarkers accepted an unknown kind and a reasonless public")
	}
	for _, want := range []string{"column users.bio: forge:pii=freetext", "column users.handle: forge:public on a column needs a reason"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "users.email") {
		t.Errorf("a valid declaration was reported:\n%v", err)
	}
}
