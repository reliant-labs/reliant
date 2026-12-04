package templates

import (
	"strings"
	"testing"
)

// renderedTaskfiles renders every Taskfile family `forge project new`
// scaffolds: the service one (with and without a frontend), the CLI one and
// the library one. `forge fix tests-capture` copies its lines from the same
// renders (the CLI one for a project with no frontend lane), so a line here
// prettier would rewrite is a line every upgrade PR commits and the
// project's own pre-commit prettier hook then refuses.
func renderedTaskfiles(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for name, c := range map[string]struct {
		tmpl     string
		frontend bool
	}{
		"Taskfile service":             {"Taskfile.yml.tmpl", true},
		"Taskfile service no frontend": {"Taskfile.yml.tmpl", false},
		"Taskfile cli":                 {"Taskfile.cli.yml.tmpl", false},
		"Taskfile library":             {"Taskfile.library.yml.tmpl", false},
	} {
		data := map[string]any{"Name": "demo", "ProjectName": "demo", "Module": "github.com/example/demo", "FrontendName": ""}
		if c.frontend {
			data["FrontendName"] = "web"
		}
		b, err := ProjectTemplates().Render(c.tmpl, data)
		if err != nil {
			t.Fatalf("render %s: %v", c.tmpl, err)
		}
		out[name] = b
	}
	return out
}

// A single-quoted scalar with no double quote inside is one prettier's YAML
// printer rewrites to double quotes (it keeps single quotes only where they
// save escaping a double quote). The CLI and library Taskfiles had ten such
// lines, `sh: '{{.FORGE}} test begin'` among them, so ranger's upgrade PR
// failed pre-commit on the lines the tests-capture codemod wrote. This is
// the check that runs everywhere, node or not.
func TestTaskfiles_NoSingleQuotesPrettierRewrites(t *testing.T) {
	for name, doc := range renderedTaskfiles(t) {
		var bad []string
		for _, s := range singleQuotedScalars(t, doc) {
			// "line N: '<value>'": a value holding a double quote stays
			// single-quoted under prettier.
			if !strings.Contains(s, `"`) {
				bad = append(bad, s)
			}
		}
		if len(bad) > 0 {
			t.Errorf("%s: single-quoted scalars prettier %s rewrites to double quotes:\n  %s",
				name, scaffoldPrettierVersion, strings.Join(bad, "\n  "))
		}
	}
}

// The real check: the pinned prettier accepts every rendered Taskfile
// unchanged (skipped without node, and in -short).
func TestTaskfiles_PrettierClean(t *testing.T) {
	RequirePrettierCheck(t, renderedTaskfiles(t))
}
