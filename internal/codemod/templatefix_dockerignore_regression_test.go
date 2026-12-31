package codemod

import (
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// The registered migration must remain active against the shipped root template.
// Its input models the older root-only scaffold, not a changed user file.
func TestDockerignoreNestedRegisteredShippedTemplate(t *testing.T) {
	shipped, err := templates.ProjectTemplates().Get(".dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	// Construct a historical scaffold independently of readiness so the test
	// observes the registered codemod's actual behavior, including dry run.
	old := oldify(t, string(shipped), dockerignoreEnvNew, dockerignoreEnvOld)
	old = oldify(t, old, dockerignoreFrontendNew, dockerignoreFrontendOld)
	assertConverges(t, "dockerignore-nested", ".dockerignore", old, string(shipped))
}
