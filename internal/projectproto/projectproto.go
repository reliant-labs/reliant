// Copyright (c) 2025 Reliant Labs

// Package projectproto is a project's wire form: as its owner reads it
// (Project), and reshaped for a viewer of a project its owner shared with
// their org (ForViewer; control-plane docs/design/org-sharing.md §4).
//
//forge:exclude-contract: stateless db-to-wire conversion of a project row; no state, nothing to mock
package projectproto

import (
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chatproto"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Project converts a project row to its wire form, as its owner reads it.
func Project(p *core.Project) *reliantv1.Project {
	proto := &reliantv1.Project{
		Id:         p.ID,
		UserId:     p.UserID,
		Name:       p.Name,
		Path:       p.Path,
		IsGitRepo:  p.IsGitRepo,
		IsForge:    p.IsForge,
		CreatedAt:  p.CreatedAt.Format(time.RFC3339),
		UpdatedAt:  p.UpdatedAt.Format(time.RFC3339),
		LastActive: p.LastActive.Format(time.RFC3339),
		// Tags label the project for every reader, a viewer too: a shared
		// project is selected by an org group's tag rule like anyone's.
		Tags:              append([]string{}, p.Tags...),
		NoCheckout:        p.NoCheckout,
		SystemGeneralChat: p.SystemGeneralChat,
	}
	if p.Description != nil {
		proto.Description = p.Description
	}
	if p.DefaultBranch != nil {
		proto.DefaultBranch = p.DefaultBranch
	}
	if p.RemoteURL != nil {
		proto.RemoteUrl = p.RemoteURL
	}
	proto.RemoteKey = p.RemoteKey
	proto.OrgId = p.OrgID
	if p.ForgeProjectName != nil {
		proto.ForgeProjectName = p.ForgeProjectName
	}
	proto.Visibility = chatproto.Visibility(authz.ProjectVisibility(p))
	if p.SharedAt != nil {
		shared := p.SharedAt.UTC().Format(time.RFC3339)
		proto.SharedAt = &shared
	}
	if p.DeleteAfter != nil {
		at := p.DeleteAfter.UTC().Format(time.RFC3339)
		proto.DeleteAfter = &at
		proto.DeletedByUserId = p.DeletedBy
		if p.PurgeStartedAt != nil {
			started := p.PurgeStartedAt.UTC().Format(time.RFC3339)
			proto.PurgeStartedAt = &started
		}
	}
	return proto
}

// NewChatsCanFollow is Project.new_chats_can_follow as p's owner reads it:
// allowed (chat_follow.enabled) and p shared with its org.
func NewChatsCanFollow(allowed bool, p *core.Project) bool {
	return allowed && !p.SystemGeneralChat && p.DeleteAfter == nil && authz.ProjectVisibility(p) == core.VisibilityOrg
}

// ForViewer reshapes out, a project as its owner reads it, for a viewer: it
// leaves out path (where the checkout lives on the owner's machine; a home
// directory names its owner) and sets viewer_access. remote_url stays: it is
// what the project is.
func ForViewer(out *reliantv1.Project) *reliantv1.Project {
	if out == nil {
		return nil
	}
	out.ViewerAccess = true
	out.Path = ""
	out.NewChatsCanFollow = false
	return out
}
