// Copyright (c) 2026 Reliant Labs
package core

import (
	"strings"
	"time"
)

// ChangeLink is one chat's link to one pull request, with what decides who may
// see it (reliant.v1.ChangeAttributionService).
type ChangeLink struct {
	PRNumber int
	// RunID is the run (workflows.id) that opened it; "" when not known.
	RunID string
	// RepositoryID is the provider's id of the repository, "" when not known.
	RepositoryID string
	// Source is one of the ChatPRLink* constants.
	Source string
	// Chat is the linked chat: the fields authz reads, and CreatedAt.
	Chat ChatRow
	// Workflow is the reference of the workflow the run (else the chat) ran.
	Workflow string
	// AuthorID and AuthorLogin are the pull request's author as the provider's
	// webhooks named them (pr_records); "" without a record.
	AuthorID    string
	AuthorLogin string
	// OwnerProviderID is the chat owner's own id at the provider, read off
	// their token; "" when not known recently enough to trust.
	OwnerProviderID string
}

// Confirmed reports whether anyone but the chat's owner may be told the chat
// made the pull request.
//
// The server opened an integration link's pull request itself. Every other
// source rests on the owner's machine (shim, worktree_pr) or on a branch name
// (head_ref), so any of them can name someone else's pull request: by a false
// report, or by a colleague's branch checked out for review. For shim and
// head_ref the pull request's author, as the provider's own webhooks named
// them, must be the chat's owner. A worktree_pr link, which the app's own
// Create PR button wrote, stands until a record names another person.
//
// Ids are compared, never logins: a login can be given up and taken by
// someone else.
func (l ChangeLink) Confirmed() bool {
	known := l.AuthorID != "" && l.OwnerProviderID != ""
	switch l.Source {
	case ChatPRLinkIntegration:
		return true
	case ChatPRLinkWorktreePR:
		// An App is no person: the machine's gh may act as one.
		return !known || l.AuthorID == l.OwnerProviderID || strings.HasSuffix(l.AuthorLogin, "[bot]")
	case ChatPRLinkShim, ChatPRLinkHeadRef:
		return known && l.AuthorID == l.OwnerProviderID
	}
	return false
}

// ChangeScope is the model calls behind a contribution: those of run RunID and
// of every run it started, or the whole chat's when RunID is "".
type ChangeScope struct {
	ChatID string
	RunID  string
}

// ChangeUsage is what a ChangeScope's model calls add up to.
type ChangeUsage struct {
	ChangeScope
	// Models are the models the agent's own turns ran on, most used first.
	Models []string
	// Shared reports whether a call is also included in another linked PR's scope.
	Shared bool
	// Owner is every call, priced where the chat's owner made it.
	// Prices are allocated per call across all linked PR scopes, including
	// links not requested or visible to the reader.
	Owner ChangeSpend
	// Org is only the calls the asked organization paid for.
	Org ChangeSpend
}

// ChangeSpend sums the cost of some model calls.
type ChangeSpend struct {
	// USDNanos is the reported cost of the priced calls; nil, never zero, when
	// none is priced.
	USDNanos *int64
	// CallsWithoutPrice are the calls that are not in USDNanos.
	CallsWithoutPrice int64
}

// Calls reports whether the spend covers any call.
func (s ChangeSpend) Calls() bool { return s.USDNanos != nil || s.CallsWithoutPrice > 0 }

// ChangeLinkQuery names pull requests of one repository.
type ChangeLinkQuery struct {
	Provider   string
	Repository string
	Numbers    []int
	// OwnerFreshAfter is how recently a chat owner's provider id must have
	// been read to be trusted.
	OwnerFreshAfter time.Time
}
