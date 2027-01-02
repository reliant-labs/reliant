// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Every agent is told to fetch and compare with origin before analysing a
// checkout, whatever preset or skills it runs with: the general and planner
// presets load no skill that says so, and research agents reported code
// hundreds of commits stale as current. It sits in the shared first block,
// with or without a working directory.
func TestSystemPrompt_SaysToCompareACheckoutWithOriginBeforeAnalysingIt(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}
	for _, workingDir := range []string{"/p", ""} {
		first := activity.getSystemPrompts(nil, workingDir, "", nil, nil, nil, false, false)[0]
		assert.Contains(t, first, "run `git fetch` and compare it with origin's default branch", "working dir %q", workingDir)
		assert.Contains(t, first, "hundreds of commits behind")
		assert.Contains(t, first, "rather than pulling into a checkout you do not own")
		assert.Less(t, strings.Index(first, "git fetch"), strings.Index(first+"IMPORTANT: Your working directory", "IMPORTANT: Your working directory"),
			"it is part of the opening paragraph, not the working-directory block")
	}
}
