// Copyright (c) 2026 Reliant Labs
package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errclass"
)

func TestChatMayUseMachine(t *testing.T) {
	mine := &core.Project{UserID: "u-1"}
	for name, tc := range map[string]struct {
		chat    *core.Chat
		project *core.Project
		may     bool
	}{
		"the owner's project":          {&core.Chat{UserID: "u-1"}, mine, true},
		"an app's chat in its project": {&core.Chat{UserID: "service-1"}, &core.Project{UserID: "service-1"}, true},
		"another person's project":     {&core.Chat{UserID: "u-2"}, mine, false},
		"a chat of nobody's":           {&core.Chat{}, &core.Project{}, false},
		"no chat":                      {nil, mine, false},
		"no project":                   {&core.Chat{UserID: "u-1"}, nil, false},
	} {
		err := ChatMayUseMachine(t.Context(), tc.chat, tc.project)
		assert.Equal(t, tc.may, err == nil, name)
		if err != nil {
			assert.Equal(t, svcerr.ClassUser, errclass.Classify(err), name)
		}
	}
}

// attachments is a chat's attached projects and their rows; a missing row is a
// read that failed.
type attachments map[string]*core.Project

func (a attachments) ListChatProjectsForChat(context.Context, string) ([]*core.ChatProject, error) {
	var rows []*core.ChatProject
	for id := range a {
		rows = append(rows, &core.ChatProject{ProjectID: id})
	}
	return rows, nil
}

func (a attachments) GetProject(_ context.Context, id string) (*core.Project, error) {
	if p := a[id]; p != nil {
		return p, nil
	}
	return nil, errors.New("the database did not answer")
}

func TestChatMayUseAMachine(t *testing.T) {
	chat := &core.Chat{ID: "c", UserID: "u-1"}
	mine, theirs := &core.Project{UserID: "u-1"}, &core.Project{UserID: "u-2"}

	assert.NoError(t, ChatMayUseAMachine(t.Context(), chat, mine, nil, nil))
	assert.NoError(t, ChatMayUseAMachine(t.Context(), chat, theirs, attachments{"a": mine}, attachments{"a": mine}))
	assert.ErrorIs(t, ChatMayUseAMachine(t.Context(), chat, theirs, attachments{"a": theirs}, attachments{"a": theirs}), ErrChatNotProjectOwners)

	// An attached project that could not be read is neither allowed nor
	// reported as someone's.
	err := ChatMayUseAMachine(t.Context(), chat, theirs, attachments{"a": nil}, attachments{"a": nil})
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrChatNotProjectOwners)
}
