// Copyright (c) 2025 Reliant Labs
package core

import (
	"strconv"
	"time"
)

// How a chat came to be linked to a pull request (chat_pr_links.source).
const (
	// ChatPRLinkWorktreePR: CreateWorktreePR opened it from the chat's
	// worktree.
	ChatPRLinkWorktreePR = "worktree_pr"
	// ChatPRLinkIntegration: a run of the chat opened it through the GitHub
	// integration (a workflow's github/pr.create step or the agent's tool),
	// recorded from the integration write ledger.
	ChatPRLinkIntegration = "integration"
	// ChatPRLinkShim: the chat's machine reported that `gh pr create` in one
	// of the chat's shell commands opened it (internal/ghshim).
	//
	// UNVERIFIED. The machine is the user's own and can report any URL, and
	// nothing checked that the chat's owner can see the repository. So a shim
	// link never changes another chat's link, and it may be shown only to the
	// chat's owner, and only as what the machine reported: repository, number
	// and URL, never a field of the pull request's pr_records row. The one
	// wider reader is reliant.v1.ChangeAttributionService: it checks the
	// reader's access to the repository, and that the owner opened the pull
	// request (ChangeLink.Confirmed).
	ChatPRLinkShim = "shim"
	// ChatPRLinkHeadRef: inferred when the pull request's record first
	// appeared, from its head branch matching the chat's worktree. The only
	// inferred source: in the same chat every other one beats it.
	ChatPRLinkHeadRef = "head_ref"
)

// ChatPRLinkGitHub is the one provider links are kept for today: the
// provider id pr_records and the integrations use.
const ChatPRLinkGitHub = "github"

// ChatPRLinkExplicit reports whether source was written by the server where
// it opened the pull request itself. Such a link settles which chats produced
// the pull request, so it removes and prevents inferred links to others. A
// machine's report (ChatPRLinkShim) is not explicit: it settles nothing about
// any chat but its own.
func ChatPRLinkExplicit(source string) bool {
	return source == ChatPRLinkWorktreePR || source == ChatPRLinkIntegration
}

// PRRef names one pull request the way every link writer knows it.
type PRRef struct {
	// Provider is the forge, today always "github".
	Provider string
	// Repository is owner/name. Writers lowercase it.
	Repository string
	Number     int
}

// URL is the pull request's web address.
func (r PRRef) URL() string {
	return "https://github.com/" + r.Repository + "/pull/" + strconv.Itoa(r.Number)
}

// ChatPRLink is one chat's link to one pull request (chat_pr_links). It
// holds facts only: no title, body, branch or URL.
type ChatPRLink struct {
	ID     string
	ChatID string
	// UserID and ProjectID are the chat's owner and project when the link
	// was written.
	UserID    string
	ProjectID string
	// RunID is the run (workflows.id) whose step opened the pull request;
	// "" when no run did.
	RunID string
	PRRef
	// RepositoryID is the provider's stable id for the repository, once a
	// pr_records row has named it; "" until then.
	RepositoryID string
	// Source is one of the ChatPRLink* constants.
	Source    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ChatPRLinkWrite is a link to write: the pull request, the chats that
// produced it, and how.
type ChatPRLinkWrite struct {
	PRRef
	// ChatIDs are the chats to link. A chat that does not exist (or was
	// deleted) is skipped, not an error.
	ChatIDs []string
	// RunID is the run (workflows.id) that opened it, or "".
	RunID string
	// Source is an explicit source (ChatPRLinkExplicit) or ChatPRLinkShim.
	Source string
	At     time.Time
}
