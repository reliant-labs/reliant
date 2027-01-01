package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// Each Taskfile family's render, reverted to the pre-v1.20.0 coverage flags
// and comment, converges back to the render byte for byte.
func TestTemplateFix_TaskfileCoverageOffUnderRace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ tmpl, seeReport string }{
		{"Taskfile.yml.tmpl", ""},
		{"Taskfile.cli.yml.tmpl", " (see test:report)"},
		{"Taskfile.library.yml.tmpl", " (see test:report)"},
	} {
		t.Run(tc.tmpl, func(t *testing.T) {
			t.Parallel()
			out, err := templates.ProjectTemplates().Render(tc.tmpl, map[string]any{"Name": "demo", "ProjectName": "demo", "FrontendName": ""})
			if err != nil {
				t.Fatal(err)
			}
			render := string(out)
			old := oldify(t, render, taskfileCoverageComment(tc.seeReport),
				"      # and records the results and -coverprofile in the run"+tc.seeReport+".\n")
			for _, lane := range []string{"unit", "integration"} {
				flags := `-covermode=atomic -coverprofile="{{.RUN}}/` + lane + `/cover.out" `
				old = oldify(t, old, "{{if not .GOTESTRACE}}"+flags+"{{end}}", flags)
			}
			assertConverges(t, "taskfile-coverage-off-under-race", "Taskfile.yml", old, render)
		})
	}

	// Ranger's hand-made lane (`- cmd:` with an -run, no comment change) is
	// wrapped too; a lane without {{.GOTESTRACE}} has no race to avoid and
	// is left alone, as is a Taskfile already fixed.
	const ranger = `      - cmd: '{{.SLOT}} {{.FORGE}} test capture --run "{{.RUN}}" --lane integration-closed-loop -- go test {{.GOTESTRACE}} -tags=integration -count=1 -json -covermode=atomic -coverprofile="{{.RUN}}/integration-closed-loop/cover.out" -timeout=10m -run ''{{.CLOSED_LOOP}}'' ./internal/app/'` + "\n"
	const noRace = `      - '{{.FORGE}} test capture --run "{{.RUN}}" --lane slow -- go test -count=1 -json -covermode=atomic -coverprofile="{{.RUN}}/slow/cover.out" ./...'` + "\n"
	got, _, _ := rewriteTaskfileCoverageOffUnderRace("Taskfile.yml", []byte(ranger+noRace))
	want := strings.Replace(ranger, `-covermode=atomic -coverprofile="{{.RUN}}/integration-closed-loop/cover.out" `,
		`{{if not .GOTESTRACE}}-covermode=atomic -coverprofile="{{.RUN}}/integration-closed-loop/cover.out" {{end}}`, 1) + noRace
	if string(got) != want {
		t.Fatalf("unexpected rewrite: %s", firstDiff(string(got), want))
	}
	if again, _, _ := rewriteTaskfileCoverageOffUnderRace("Taskfile.yml", got); again != nil {
		t.Fatalf("an already wrapped lane must be left alone, got %s", again)
	}
}
