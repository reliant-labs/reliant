package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// Each Taskfile family's render, reverted to the pre-v1.35.0 -count=1 unit lane
// and comment, converges back to the render byte for byte.
func TestTemplateFix_TaskfileCacheableTestLanes(t *testing.T) {
	t.Parallel()
	const (
		unit    = `go test {{.GOTESTRACE}} -json {{if not .GOTESTRACE}}-covermode=atomic -coverprofile="{{.RUN}}/unit/`
		unitOld = `go test {{.GOTESTRACE}} -count=1 -json {{if not .GOTESTRACE}}-covermode=atomic -coverprofile="{{.RUN}}/unit/`
	)
	for _, tmpl := range []string{"Taskfile.yml.tmpl", "Taskfile.cli.yml.tmpl", "Taskfile.library.yml.tmpl"} {
		t.Run(tmpl, func(t *testing.T) {
			t.Parallel()
			out, err := templates.ProjectTemplates().Render(tmpl, map[string]any{"Name": "demo", "ProjectName": "demo", "FrontendName": ""})
			if err != nil {
				t.Fatal(err)
			}
			render := string(out)
			old := oldify(t, render, taskfileCacheAnchor+taskfileCacheComment, taskfileCacheAnchor)
			old = oldify(t, old, unit, unitOld)
			assertConverges(t, "taskfile-cacheable-test-lanes", "Taskfile.yml", old, render)
			// test:integration and test:e2e talk to services over the
			// network and keep their -count=1.
			for _, l := range strings.Split(render, "\n") {
				if (strings.Contains(l, "--lane e2e") || strings.Contains(l, "--lane integration")) && !strings.Contains(l, " -count=1 ") {
					t.Fatalf("the render lost a network lane's -count=1: %s", l)
				}
			}
		})
	}

	// The integration lanes, a project's own and the e2e lane keep their
	// -count=1: only the unit lane is rewritten.
	const custom = `      - '{{.FORGE}} test capture --run "{{.RUN}}" --lane integration -- go test {{.GOTESTRACE}} -count=1 -json ./...'` + "\n" +
		`      - '{{.FORGE}} test capture --run "{{.RUN}}" --lane integration-closed-loop -- go test -count=1 -json ./internal/app/'` + "\n" +
		`      - '{{.FORGE}} test capture --run "{{.RUN}}" --lane e2e -- go test -tags=e2e -v -count=1 -json ./e2e/...'` + "\n"
	if got, _, _ := rewriteTaskfileCacheableTestLanes("Taskfile.yml", []byte(custom)); got != nil {
		t.Fatalf("an integration, project or e2e lane was rewritten: %s", got)
	}
}
