// Copyright (c) 2025 Reliant Labs

package authz

import "github.com/reliant-labs/reliant/internal/db/core"

// OrgReaderVerdict is how an ORG READER reads a chat (OrgReaderChatAccess):
// allowed, or the one reason it may not.
type OrgReaderVerdict uint8

const (
	// OrgReaderAllowed reads the chat as a viewer.
	OrgReaderAllowed OrgReaderVerdict = iota
	// OrgReaderAbsent is no chat: none was read, or its project is
	// scheduled for deletion (a chat absent to everyone).
	OrgReaderAbsent
	// OrgReaderOtherOrg is a chat of another org, or of none.
	OrgReaderOtherOrg
	// OrgReaderPrivate is a chat of the org its owner has not shared with it.
	OrgReaderPrivate
)

// OrgReaderChatAccess is how an ORG READER of orgID reads chat. An org
// reader is not a person: it is a service reading on behalf of an org as a
// whole (control-plane's LLM-as-judge worker, authenticated by the internal
// service credential; forge docs/proposals/llm-agent-observability.md §17),
// so it holds no membership, no grant and no credential of a member.
//
// It reads exactly what every live member of orgID may read of a chat
// without a grant (denyRead's shared half): a chat of orgID its owner shared
// with its org, or one that follows a project shared with it (chatVisibility),
// as a VIEWER, never more. A private chat is
// never read, whoever owns it and whatever its chat_members say, and a chat
// of any other org (or of none) never is. The Access is AccessViewer when
// allowed, so the caller shapes its answer for a viewer (Access.Viewer); it
// is AccessNone otherwise. The verdict names why, for a caller that is
// itself a trusted service; a person-facing site never shows it.
func OrgReaderChatAccess[C chatRecord](chat C, orgID string) (Access, OrgReaderVerdict) {
	r := chatResource(chat)
	switch {
	case !r.present:
		return AccessNone, OrgReaderAbsent
	case orgID == "" || r.orgID != orgID:
		return AccessNone, OrgReaderOtherOrg
	case r.visibility != core.VisibilityOrg:
		return AccessNone, OrgReaderPrivate
	}
	return AccessViewer, OrgReaderAllowed
}
