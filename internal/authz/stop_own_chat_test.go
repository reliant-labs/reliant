// Copyright (c) 2026 Reliant Labs

package authz

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// An owner can always stop their chat, and only they: CanStopOwnChat holds
// whatever the state of the chat's project or the owner's membership, and
// keeps every other refusal.
func TestCanStopOwnChat(t *testing.T) {
	quietLogs(t)
	chat := func(deleted bool, org, endUser string) (*core.Chat, *core.ChatRow) {
		var orgID, endUserID *string
		if org != "" {
			orgID = &org
		}
		if endUser != "" {
			endUserID = &endUser
		}
		return &core.Chat{ID: "c", UserID: "alice", OrgID: orgID, EndUserID: endUserID, ProjectDeleted: deleted},
			&core.ChatRow{ID: "c", UserID: "alice", OrgID: orgID, EndUserID: endUserID, ProjectDeleted: deleted}
	}
	member := WithMembership(context.Background(), everyone{})
	left := WithMembership(context.Background(), members{})
	outage := WithMembership(context.Background(), members{err: errors.New("unavailable")})

	for _, tc := range []struct {
		name    string
		ctx     context.Context
		caller  string
		deleted bool
		org     string
		endUser string
		want    bool
	}{
		{"the owner", member, "alice", false, "acme", "", true},
		{"the project is scheduled for deletion", member, "alice", true, "acme", "", true},
		{"the owner left the org", left, "alice", false, "acme", "", true},
		{"membership cannot be read", outage, "alice", false, "acme", "", true},
		{"membership was never wired", context.Background(), "alice", false, "acme", "", true},
		{"a credential of the chat's org", WithCredentialOrg(member, "acme"), "alice", false, "acme", "", true},
		{"a credential of another org", WithCredentialOrg(member, "globex"), "alice", false, "acme", "", false},
		{"a bound credential, no org on the row, the default org", WithCredentialOrg(member, "acme"), "alice", false, "", "", true},
		{"a bound credential, no org on the row, no way to tell its org", WithCredentialOrg(outage, "acme"), "alice", false, "", "", false},
		{"the end user's own session", WithEndUser(member, "eu-a"), "alice", true, "acme", "eu-a", true},
		{"another end user's session", WithEndUser(member, "eu-b"), "alice", false, "acme", "eu-a", false},
		{"an end user's session, a chat of no end user", WithEndUser(member, "eu-a"), "alice", false, "acme", "", false},
		{"someone else", member, "bob", false, "acme", "", false},
		{"nobody", member, "", false, "acme", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, r := chat(tc.deleted, tc.org, tc.endUser)
			if got := CanStopOwnChat(tc.ctx, tc.caller, c); got != tc.want {
				t.Errorf("CanStopOwnChat = %v, want %v", got, tc.want)
			}
			if got := CanStopOwnChat(tc.ctx, tc.caller, r); got != tc.want {
				t.Errorf("CanStopOwnChat(row) = %v, want %v", got, tc.want)
			}
		})
	}
	var noChat *core.Chat
	var noRow *core.ChatRow
	if CanStopOwnChat(member, "alice", noChat) || CanStopOwnChat(member, "alice", noRow) {
		t.Error("a missing chat may be stopped")
	}
}
