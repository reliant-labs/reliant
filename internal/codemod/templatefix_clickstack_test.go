package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

func TestTemplateFix_ClickStackBootstrapTimeout(t *testing.T) {
	t.Parallel()
	const name = "clickstack-bootstrap-timeout"
	c, ok := Lookup(name)
	if !ok || !c.Scoped {
		t.Fatalf("want scoped fix, got %+v", c)
	}
	src, err := templates.ProjectTemplates().Get("docker-compose.yml.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	// Keep unrelated edits both inside the service and elsewhere in Compose.
	render := strings.Replace(string(src), "  clickstack:\n    image:", "  clickstack:\n    cpus: 2\n    image:", 1) + "\n# project customization\n"
	old := oldify(t, render, clickStackBootstrapSetup, "")
	assertConverges(t, name, "docker-compose.yml", old, render)
}

func TestTemplateFix_ClickStackBootstrapTimeoutUnknownWrapper(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"services:\n  clickstack:\n    entrypoint: ./custom-start.sh\n",
		"services:\n  clickstack:\n    entrypoint: ./custom-start.sh\n    # bootstrap_timeout is managed separately\n",
		"services:\n  telemetry:\n    image: clickhouse/clickstack-local:2.40.0\n",
	} {
		t.Run(src, func(t *testing.T) {
			dir := t.TempDir()
			tfWrite(t, dir, "docker-compose.yml", src)
			for _, write := range []bool{false, true} {
				rep := runFix(t, dir, "clickstack-bootstrap-timeout", write)
				if rep.Changed() || len(rep.Next) != 1 || !strings.Contains(rep.Next[0], "before starting the image") || !strings.Contains(rep.Next[0], "bootstrap_timeout: 60s") {
					t.Fatalf("want actionable hint and no rewrite, got %+v", rep)
				}
				if got := tfRead(t, dir, "docker-compose.yml"); got != src {
					t.Fatalf("changed unknown wrapper: %s", got)
				}
			}
		})
	}
}

func TestRewriteClickStackBootstrapTimeoutIgnoresOtherServices(t *testing.T) {
	t.Parallel()
	// An anchor or timeout in another service cannot satisfy this fix.
	src := "services:\n  clickstack:\n    entrypoint: ./custom.sh\n  other:\n" + clickStackBootstrapAnchor + "\n" + clickStackBootstrapSetup
	if out, _, next := rewriteClickStackBootstrapTimeout("docker-compose.yml", []byte(src)); out != nil || next == "" {
		t.Fatalf("another service must not be patched: out %q, next %q", out, next)
	}
	if out, _, next := rewriteClickStackBootstrapTimeout("docker-compose.yml", []byte("services:\n  app:\n    image: app\n")); out != nil || next != "" {
		t.Fatalf("no ClickStack needs no fix: out %q, next %q", out, next)
	}
}

func TestTemplateFix_ClickStackSupervisorCheck(t *testing.T) {
	t.Parallel()
	const name = "clickstack-supervisor-check"
	src, err := templates.ProjectTemplates().Get("docker-compose.yml.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	render := strings.Replace(string(src), "  clickstack:\n    image:", "  clickstack:\n    cpus: 2\n    image:", 1) + "\n# project customization\n"
	old := oldify(t, render, clickStackSupervisorCheck, clickStackSupervisorCheckOld)
	assertConverges(t, name, "docker-compose.yml", old, render)

	// A check the project changed is named, never guessed at.
	dir := t.TempDir()
	edited := "services:\n  clickstack:\n    entrypoint: [sh, -c, \"pgrep -x opampsupervisor || restart\"]\n"
	tfWrite(t, dir, "docker-compose.yml", edited)
	rep := runFix(t, dir, name, true)
	if rep.Changed() || len(rep.Next) != 1 || !strings.Contains(rep.Next[0], "/usr/local/bin/opampsupervisor") || tfRead(t, dir, "docker-compose.yml") != edited {
		t.Fatalf("want the line to change by hand and no rewrite, got %+v", rep)
	}
}
