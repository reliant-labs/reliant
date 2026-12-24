package templates_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/reliant-labs/forge/pkg/observe/genai/conventions"
)

const llmMigrationSkill = "forge/observability/llm-migration/SKILL.md"

// TestLLMMigrationSkillMappingsMatchTheConventionsTable holds the guide's
// "what normalises at ingest" rows to pkg/observe/genai/conventions, so the
// guide cannot promise a mapping the table does not carry (or keep one the
// table dropped).
func TestLLMMigrationSkillMappingsMatchTheConventionsTable(t *testing.T) {
	t.Parallel()
	body, ok := shippedSkills(t)[llmMigrationSkill]
	if !ok {
		t.Fatalf("%s is not shipped", llmMigrationSkill)
	}
	_, after, ok := strings.Cut(body, "## What normalises at ingest")
	if !ok {
		t.Fatal("the guide has no \"What normalises at ingest\" section")
	}
	section, _, _ := strings.Cut(after, "\n## ")

	copies := map[[2]string]bool{}
	for _, r := range conventions.Rules() {
		if r.Copy != "" {
			copies[[2]string{r.Copy, r.Set}] = true
		}
	}
	row := regexp.MustCompile("^\\| `([^`]+)` \\| `([^`]+)` \\|$")
	rows := 0
	for _, line := range strings.Split(section, "\n") {
		m := row.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		rows++
		if !copies[[2]string{m[1], m[2]}] {
			t.Errorf("guide says %s becomes %s, but conventions.Rules has no such copy rule", m[1], m[2])
		}
	}
	if rows == 0 {
		t.Fatal("found no mapping rows in the guide's table")
	}
}

// TestLLMMigrationSkillSQLPassesTheGuard keeps the guide's example query one a
// hosted env accepts: obs query runs it through the same guard as a dashboard
// panel.
func TestLLMMigrationSkillSQLPassesTheGuard(t *testing.T) {
	t.Parallel()
	body := shippedSkills(t)[llmMigrationSkill]
	m := regexp.MustCompile("(?s)<<'SQL'\n(.*?)\nSQL\n").FindStringSubmatch(body)
	if m == nil {
		t.Fatal("the guide has no SQL heredoc")
	}
	if err := dashspec.CheckSQL(m[1]); err != nil {
		t.Errorf("the guide's SQL is refused by the guard: %v", err)
	}
}

// TestLLMMigrationSkillGivesTheLangfuseEndpointAndCredential pins the
// Langfuse switch to what the hosted edge serves (control-plane gateway.k,
// "Langfuse alias"): Langfuse's OTLP traces path, Basic auth whose password is
// the ingest token, and a base URL that is the OTLP edge. A guide that
// pointed LANGFUSE_BASE_URL anywhere else, or told users to put the token in
// the public key, would send them to a 401 or a 404.
func TestLLMMigrationSkillGivesTheLangfuseEndpointAndCredential(t *testing.T) {
	t.Parallel()
	body := shippedSkills(t)[llmMigrationSkill]
	for _, want := range []string{
		"/api/public/otel/v1/traces",
		"`Authorization: Basic base64(<anything>:<ingest token>)`",
		"LANGFUSE_SECRET_KEY=<the forge obs init token>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the guide does not say %q", want)
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if v, ok := strings.CutPrefix(line, "LANGFUSE_BASE_URL="); ok && !strings.HasPrefix(v, "https://otlp.reliantapi.com") {
			t.Errorf("the guide sets LANGFUSE_BASE_URL to something other than the OTLP edge: %q", line)
		}
	}
	if strings.Contains(body, "**Not built.** Coming. Do not set it.") {
		t.Error("the guide still marks the Langfuse path alias as not built")
	}
}
