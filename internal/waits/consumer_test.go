// Copyright (c) 2026 Reliant Labs

package waits_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/waits"
)

type nudge struct{ provider, resource, family string }

type fakeNudges struct {
	calls []nudge
	moved int64
	err   error
}

func (f *fakeNudges) NudgeWaitsByWatch(_ context.Context, provider, resource, family string) (int64, error) {
	f.calls = append(f.calls, nudge{provider, resource, family})
	return f.moved, f.err
}

// Each (repository, family) a delivery's events concern is nudged once;
// events no wait watches, events with no repository and other providers'
// are not.
func TestConsumer_NudgesEachWatchedFamilyOnce(t *testing.T) {
	t.Parallel()
	store := &fakeNudges{moved: 2}
	c := waits.NewConsumer(store)

	moved := c.Nudge(context.Background(), "github", []waits.Event{
		{Type: "pull_request.closed", ResourceKey: "42"},
		{Type: "pull_request.labeled", ResourceKey: "42"},
		{Type: "pull_request_review.submitted", ResourceKey: "42"},
		{Type: "push.received", ResourceKey: "42"},
		{Type: "check_suite.completed", ResourceKey: "7"},
		{Type: "issues.opened", ResourceKey: "42"},
		{Type: "pull_request.closed", ResourceKey: ""},
	})

	assert.Equal(t, []nudge{
		{"github", "42", "pull_request"},
		{"github", "42", "pull_request_review"},
		{"github", "42", "push"},
		{"github", "7", "check_suite"},
	}, store.calls)
	assert.Equal(t, int64(8), moved)

	store.calls = nil
	assert.Zero(t, c.Nudge(context.Background(), "slack", []waits.Event{{Type: "push.received", ResourceKey: "42"}}))
	assert.Empty(t, store.calls)
}

// A nudge that fails is not the delivery's failure: it is logged and the
// rest of the delivery's families are still nudged.
func TestConsumer_FailureIsBestEffort(t *testing.T) {
	t.Parallel()
	store := &fakeNudges{err: errors.New("database is down")}

	moved := waits.NewConsumer(store).Nudge(context.Background(), "github", []waits.Event{
		{Type: "pull_request.closed", ResourceKey: "42"},
		{Type: "push.received", ResourceKey: "42"},
	})

	assert.Zero(t, moved)
	assert.Len(t, store.calls, 2)
}

func TestEventFamily(t *testing.T) {
	t.Parallel()
	for typ, want := range map[string]string{
		"pull_request.closed":           "pull_request",
		"pull_request_review.submitted": "pull_request_review",
		"push.received":                 "push",
		"check_suite.completed":         "check_suite",
		"check_run.completed":           "",
		"workflow_run.completed":        "",
		"":                              "",
	} {
		assert.Equal(t, want, waits.EventFamily(typ), typ)
	}
}
