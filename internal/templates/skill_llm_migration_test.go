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

// TestLLMMigrationSkillDoesNotPromiseUnbuiltFeatures pins the guide's
// honesty: the Langfuse path alias is not built, so no instruction may set
// LANGFUSE_BASE_URL to a forge endpoint.
func TestLLMMigrationSkillDoesNotPromiseUnbuiltFeatures(t *testing.T) {
	t.Parallel()
	body := shippedSkills(t)[llmMigrationSkill]
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, "LANGFUSE_BASE_URL=") {
			t.Errorf("the guide shows setting LANGFUSE_BASE_URL, which forge's edge does not serve yet: %q", line)
		}
	}
	if !strings.Contains(body, "**Not built.** Coming.") {
		t.Error("the guide must keep marking the Langfuse path alias as not built")
	}
}
