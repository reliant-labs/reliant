// Copyright (c) 2025 Reliant Labs

package authz_test

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// An org reader reads only a chat of its org that its owner shared with the
// org, and only as a viewer: never a private chat (whoever owns it), never
// another org's, never one of a project being deleted.
func TestOrgReaderChatAccess(t *testing.T) {
	t.Parallel()
	acme, globex := "acme", "globex"
	chat := func(org *string, vis core.Visibility) *core.ChatRow {
		return &core.ChatRow{ID: "c", UserID: "bob", OrgID: org, Visibility: vis}
	}
	deleted := chat(&acme, core.VisibilityOrg)
	deleted.ProjectDeleted = true
	for _, tt := range []struct {
		name    string
		chat    *core.ChatRow
		org     string
		verdict authz.OrgReaderVerdict
	}{
		{"shared", chat(&acme, core.VisibilityOrg), "acme", authz.OrgReaderAllowed},
		{"private", chat(&acme, ""), "acme", authz.OrgReaderPrivate},
		{"another org's shared chat", chat(&globex, core.VisibilityOrg), "acme", authz.OrgReaderOtherOrg},
		{"no org", chat(nil, core.VisibilityOrg), "acme", authz.OrgReaderOtherOrg},
		{"no org asked", chat(&acme, core.VisibilityOrg), "", authz.OrgReaderOtherOrg},
		{"missing", nil, "acme", authz.OrgReaderAbsent},
		{"project being deleted", deleted, "acme", authz.OrgReaderAbsent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			access, verdict := authz.OrgReaderChatAccess(tt.chat, tt.org)
			if verdict != tt.verdict {
				t.Fatalf("verdict = %v, want %v", verdict, tt.verdict)
			}
			if tt.verdict == authz.OrgReaderAllowed {
				if access != authz.AccessViewer || !access.Viewer() {
					t.Fatalf("access = %v, want a viewer's", access)
				}
			} else if access != authz.AccessNone {
				t.Fatalf("access = %v, want none", access)
			}
		})
	}
}
