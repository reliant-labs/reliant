// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/workflow/builtin"
)

// What a service leaves empty is often there and null, and orValue('') stands
// in only for a field that is missing: string(x.?f.orValue('')) of a null
// fails the step. The first brief on real data ended that way, on an all-day
// event's null start time.

// stringOfOptional is string( applied straight to an optional with a default
// that is not null, in either quoting YAML allows.
var stringOfOptional = regexp.MustCompile(`(^|[^A-Za-z0-9_.])string\((?:[^()]|\([^()]*\))*\.orValue\((?:[^()n]|n[^u()])(?:[^()]|\([^()]*\))*\)\)`)

func unsafeStringReads(src string) []string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		for _, m := range stringOfOptional.FindAllString(line, -1) {
			if !strings.Contains(m, "coalesce(") {
				out = append(out, strings.TrimSpace(m))
			}
		}
	}
	return out
}

func TestDailyBrief_NullFieldsAreRead(t *testing.T) {
	t.Parallel()
	for _, file := range []string{dailyBriefFile, "autopilot-agent.yaml"} {
		src, err := builtin.BuiltinWorkflowsFS.ReadFile(file)
		require.NoError(t, err)
		assert.Empty(t, unsafeStringReads(string(src)), "%s: a null field fails these; write string(coalesce(x.?f.orValue(null), ''))", file)
	}

	// The pattern it looks for, so the test cannot pass by finding nothing.
	assert.Len(t, unsafeStringReads("a: {{ string(e.?id.orValue('')) + string(r[?k].orValue(k in ['x'] ? 'a' : 'b')) }}\nb: \"{{ string(n.?at.orValue(0)) }}\""), 3)
	assert.Empty(t, unsafeStringReads("a: {{ string(coalesce(e.?id.orValue(null), '')) + string(m.expires_at) + substring(e.?i.orValue(0)) }}"))
}

// Each step that opens what a source returned tolerates failure, so a record
// it cannot read costs that source and not the brief. A compute step that does
// not is one that only puts together what the steps before it made.
func TestDailyBrief_OnlyAssemblyStepsMayFailTheBrief(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	var strict []string
	for _, raw := range doc["nodes"].([]any) {
		n := raw.(map[string]any)
		if n["type"] == "compute" && n["tolerate_failure"] != true {
			strict = append(strict, n["id"].(string))
		}
	}
	assert.ElementsMatch(t, []string{"route", "lists", "work", "known_platforms", "security_facts", "parts", "sources", "probe_input", "agenda", "reports", "facts",
		"evidence", "used", "order", "doc", "render", "deliver", "delivered"}, strict)
	for _, id := range strict {
		for name, raw := range mapAt(t, nodeByID(t, doc, id), "outputs") {
			expr, _ := raw.(string)
			assert.NotRegexp(t, `\.\??data\.\?(items|runs|issues|alerts|envs|routine|environments)[^!=]*\.(map|filter)\(`, expr, "%s.%s opens a source's answer: give it a step of its own", id, name)
		}
	}
}
