// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// create_gtm_share_link makes a DRAFT link as the chat's agent and returns
// its url once, saying a person activates it.
func TestCreateGtmShareLink(t *testing.T) {
	m := gtmMock(t)
	m.CreateShareLinkFunc = func(_ context.Context, a gtm.Actor, in gtm.CreateShareLinkInput) (gtm.ShareLink, error) {
		assert.Equal(t, gtmAgent, a)
		assert.Equal(t, "item-1", in.ItemID)
		assert.Equal(t, "c-1", in.RecipientContactID)
		assert.False(t, in.Activate, "an agent never activates")
		require.NotNil(t, in.ExpiresAt)
		assert.WithinDuration(t, time.Now().Add(30*24*time.Hour), *in.ExpiresAt, time.Minute)
		return gtm.ShareLink{ID: "l-1", URL: "https://share.example.com/s/tok", Status: gtm.ShareLinkDraft, TargetKind: gtm.ShareTargetItem,
			RecipientLabel: "Jane Doe (Acme)", ExpiresAt: in.ExpiresAt, Revision: 1}, nil
	}
	out := decodeGTM(t, runGTM(t, newGTMTestTool(ToolCreateGtmShareLink, m, nil), gtmTestChat,
		`{"item_id":" item-1 ","recipient_contact_id":"c-1","expires_in_days":30}`))
	assert.Equal(t, "https://share.example.com/s/tok", out["url"])
	assert.Equal(t, "DRAFT", out["status"])
	assert.Equal(t, "ITEM", out["target_kind"])
	assert.Equal(t, "Jane Doe (Acme)", out["recipient"])
	assert.Contains(t, out["note"], "until a person activates it")

	t.Run("an out-of-range expiry saves nothing", func(t *testing.T) {
		resp := runGTM(t, newGTMTestTool(ToolCreateGtmShareLink, m, nil), gtmTestChat, `{"item_id":"item-1","expires_in_days":400}`)
		require.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "Nothing was saved")
	})
	t.Run("share links off is said plainly", func(t *testing.T) {
		m.CreateShareLinkFunc = func(context.Context, gtm.Actor, gtm.CreateShareLinkInput) (gtm.ShareLink, error) {
			return gtm.ShareLink{}, gtm.ErrShareLinksUnavailable
		}
		resp := runGTM(t, newGTMTestTool(ToolCreateGtmShareLink, m, nil), gtmTestChat, `{"item_id":"item-1"}`)
		require.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "share links are not turned on")
	})
}
