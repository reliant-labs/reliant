// Copyright (c) 2026 Reliant Labs

package authz

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// NewChat is what decides who a chat being started is read by.
type NewChat struct {
	// Allowed is the deployment's switch (chat_follow.enabled).
	Allowed bool
	// Requested: the start asked for the chat to follow its project.
	Requested bool
	// OrdinaryStart: an ordinary chat start, not a manual or command-line
	// run, a builder test, an API start or an automation's.
	OrdinaryStart bool
	// General: a general conversation.
	General bool
	// EndUserID and EngineAppID are the chat's: set for a Reliant Engine
	// start.
	EndUserID, EngineAppID *string
	// OrgID is the chat's org.
	OrgID *string
	// ProjectIDs are every project the chat works in, its own and the
	// attached ones; Projects is those of them that were read, as locked.
	ProjectIDs []string
	Projects   []*core.Project
}

// NewChatVisibility is who chat c is stored to be read by when it is created:
// the same as its project (VisibilityProject) only when every condition below
// holds, else its owner alone. It is the one place a new chat is shared.
func NewChatVisibility(ctx context.Context, c NewChat) core.Visibility {
	switch {
	case !c.Allowed, !c.Requested, !c.OrdinaryStart, c.General:
	case !personCredential(ctx), endUserBound(ctx):
	case c.EndUserID != nil, c.EngineAppID != nil:
	case !EveryProjectShared(c.OrgID, c.ProjectIDs, c.Projects):
	default:
		return core.VisibilityProject
	}
	return core.VisibilityPrivate
}

// EveryProjectShared reports whether a chat of chatOrg in projectIDs may be
// stored as following its project: each of them is among projects, not
// scheduled for deletion, and shared with that org. False for no projects at
// all. The answer holds only while the projects are locked
// (store.LockProjectsForFollow).
func EveryProjectShared(chatOrg *string, projectIDs []string, projects []*core.Project) bool {
	byID := make(map[string]*core.Project, len(projects))
	for _, p := range projects {
		byID[p.ID] = p
	}
	for _, id := range projectIDs {
		p := byID[id]
		if p == nil || p.DeleteAfter != nil || p.SystemGeneralChat || !sharedInOrg(p.Visibility, chatOrg, p.OrgID) {
			return false
		}
	}
	return len(projectIDs) > 0
}

// ChatFollowChange is ChatShareChange for setting chat to follow its project.
// It is sharing it: the owner alone, as a person, and only a chat with an org.
// Whether its projects are shared is the caller's to check
// (EveryProjectShared) in the transaction that applies the change.
func ChatFollowChange[C chatRecord](ctx context.Context, userID string, chat C, id string) (core.ShareChange, error) {
	c, err := shareChange(ctx, userID, chatResource(chat), core.ShareKindChat, id, core.VisibilityOrg)
	if err != nil {
		return core.ShareChange{}, err
	}
	c.Follow = true
	return c, nil
}
