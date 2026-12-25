// Copyright (c) 2025 Reliant Labs
package writeledger

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/provenance"
	"github.com/reliant-labs/reliant/internal/integrations/webhook/linear"
)

// The Linear planner and the Linear parser never call each other, yet a
// write's echo has to match its intent field for field. These run the
// planner's output against the parser's output for the same logical write,
// over the parser's own (constructed) fixtures.

const (
	linearIssueUUID = "99999999-9999-4999-8999-999999999999"
	linearInProg    = "77777777-7777-4777-8777-777777777772"
	linearReady     = "66666666-6666-4666-8666-666666666661"
	linearAssignee  = "55555555-5555-4555-8555-555555555555"
)

func linearEchoes(t *testing.T, fixture string) map[string][]*provenance.Echo {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "webhook", "linear", "testdata", fixture+".json"))
	require.NoError(t, err)
	parsed, err := linear.Parse(body)
	require.NoError(t, err)
	out := map[string][]*provenance.Echo{}
	for _, ev := range parsed.Events {
		require.NotNil(t, ev.Echo, ev.Type)
		out[ev.Type] = append(out[ev.Type], ev.Echo)
	}
	return out
}

// sameIssue: the write's scope is one of the two names the echo gives.
func sameIssue(t *testing.T, p plan, echo *provenance.Echo) {
	t.Helper()
	assert.Contains(t, []string{echo.Scope, echo.AltScope}, p.scope)
}

func TestALinearCommentWriteAgreesWithItsEcho(t *testing.T) {
	for _, ref := range []string{"ENG-42", "eng-42", linearIssueUUID, "99999999-9999-4999-8999-999999999999"} {
		p := planFor("linear", "comment.create", map[string]any{"issue_id": ref, "body": "Can you look at the retry logic here?\n"})
		echo := linearEchoes(t, "Comment.create")["comment.created"][0]
		sameIssue(t, p, echo)
		assert.Equal(t, p.correlation.ObjectKind, echo.ObjectKind)
		assert.Contains(t, p.correlation.Events, echo.EventType)
		assert.Equal(t, p.correlation.BodySHA256, echo.BodySHA256)
		assert.Equal(t, "id", p.objectFrom, "the comment's id is what an exact match compares")
		assert.Equal(t, "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb1", echo.ObjectID)
	}
}

func TestALinearIssueUpdateAgreesWithEachOfItsEchoes(t *testing.T) {
	p := planFor("linear", "issue.update", map[string]any{
		"issue_id": "ENG-42", "state_id": linearInProg, "add_label_ids": []any{linearReady}, "assignee_id": linearAssignee,
	})
	assert.Equal(t, []string{"issue.state_changed", "issue.labeled", "issue.assigned"}, p.correlation.Events)
	assert.Empty(t, p.objectFrom, "the issue is not recorded as the object: an id match on it would take every change to it for ours")

	state := linearEchoes(t, "Issue.update.state")["issue.state_changed"][0]
	sameIssue(t, p, state)
	assert.Equal(t, p.correlation.State, state.State)
	assert.Empty(t, state.Label, "a state echo reports only the state")

	labels := linearEchoes(t, "Issue.update.labels_added")["issue.labeled"]
	require.Len(t, labels, 2)
	assert.Contains(t, p.correlation.Labels, labels[0].Label, "agent:ready was ours")
	assert.NotContains(t, p.correlation.Labels, labels[1].Label, "ui was not")
	assert.Empty(t, labels[0].State, "a label echo reports only the label")

	assigned := linearEchoes(t, "Issue.update.assigned")["issue.assigned"][0]
	assert.Equal(t, p.correlation.Assignees, assigned.Assignees)
}

// A Linear action that writes nothing an event echoes, or names no issue,
// keeps the integration-wide row every other integration gets.
func TestLinearWritesWithoutAnEchoKeepTheIntegrationScope(t *testing.T) {
	p := planFor("linear", "issue.update", map[string]any{"state_id": linearInProg})
	assert.Equal(t, "linear:", p.scope)
	p = planFor("linear", "something.else", map[string]any{"issue_id": "ENG-1"})
	assert.Equal(t, "linear:", p.scope)
	raw, err := json.Marshal(p.correlation)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(raw))
}
