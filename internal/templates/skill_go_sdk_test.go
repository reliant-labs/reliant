package templates_test

import (
	"strings"
	"testing"
)

func TestGoSDKSkillPublishesTheNestedModule(t *testing.T) {
	t.Parallel()
	skills := shippedSkills(t)
	// The recipe is for every project other modules import, not only a
	// migrated CLI: the skills a service project's author reads when asked
	// to ship or publish (greenfield's "Ship it", the deploy hub) point at it
	// too. Ranger, a service project, released v0.2.0 without finding it.
	for _, from := range []string{"forge/migration-cli/SKILL.md", "forge/greenfield/SKILL.md", "forge/deploy/SKILL.md"} {
		if !strings.Contains(skills[from], "`migration-cli/go-sdk`") {
			t.Errorf("%s must point SDK authors at the release recipe", from)
		}
	}
	body := skills["forge/migration-cli/go-sdk/SKILL.md"]
	for _, want := range []string{
		"git push origin refs/tags/gen/v0.3.0",
		"go mod edit -require=github.com/acme/dispatch/gen@v0.3.0",
		"dependencies' `replace` directives are\nignored",
		"outside** the repo",
		"export GOWORK=off",
		"go get github.com/acme/dispatch/pkg/client@v0.3.0",
		"go list -m github.com/acme/dispatch/gen",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Go SDK release recipe missing %q", want)
		}
	}
}
