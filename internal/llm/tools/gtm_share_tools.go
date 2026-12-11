// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// create_gtm_share_link: a DRAFT share link to a GTM item or asset
// (internal/gtm share.go). Like every GTM tool (gtm_tools.go) it acts as
// gtm.Actor{Kind: Agent} for the chat's user, in the chat's org, is
// feature-gated behind GTM and server-placed. A DRAFT serves nothing: only a
// person makes it live, so nothing an agent does here publishes. It is not
// withheld from unattended runs for that reason.

const ToolCreateGtmShareLink = names.ToolCreateGtmShareLink

type CreateGtmShareLinkParams struct {
	ItemID             string `json:"item_id,omitempty" jsonschema:"description=The item to share (list_gtm_calendar): its title and text. Exactly one of item_id and asset_id."`
	AssetID            string `json:"asset_id,omitempty" jsonschema:"description=The asset to share (a file attached to an item or campaign). Exactly one of item_id and asset_id."`
	RecipientContactID string `json:"recipient_contact_id,omitempty" jsonschema:"description=For a per-recipient link: the contact it is for (list_gtm_prospects). The link then records when that person opened it."`
	Label              string `json:"label,omitempty" jsonschema:"description=A short note on the link for the org's own list (at most 200 characters), e.g. 'Acme Ventures, November update'."`
	ExpiresInDays      int    `json:"expires_in_days,omitempty" jsonschema:"description=Days until the link stops working (1 to 366). Omit for no expiry."`
}

type gtmShareLinkView struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	Status     string `json:"status"`
	TargetKind string `json:"target_kind"`
	Recipient  string `json:"recipient,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
	Revision   int32  `json:"revision"`
	Note       string `json:"note"`
}

const gtmShareLinkNote = "This link is a DRAFT: it shows nothing to anyone until a person activates it, either in the item's Share by link panel in GTM or by approving the send card of an email whose body contains the url (the approval activates it, with the send). The url is shown only now; put it where it is needed (an email draft's body) rather than asking for it again. Opens are recorded (when, and a coarse client); the page tells the reader so."

const createGtmShareLinkDescription = "Make a DRAFT share link to a GTM item (its title and text) or an asset (a file), for a person to activate. Returns the link's url, once: an https address on the org's share site that, once a person activates it, shows the item's text as it was at activation (later edits do not change it) or the file, to whoever has the url. A DRAFT shows nothing. With recipient_contact_id the link is that contact's own, so the org can see when they opened it; make one per recipient. Use share links in investor updates and warm one-to-one email, never in first-contact cold email. Unavailable when share links are not turned on for this server, and for assets when file storage is not set up."

func createGtmShareLink(ctx context.Context, svc GTMService, actor gtm.Actor, p CreateGtmShareLinkParams) ToolResponse {
	in := gtm.CreateShareLinkInput{
		ItemID:             strings.TrimSpace(p.ItemID),
		AssetID:            strings.TrimSpace(p.AssetID),
		RecipientContactID: strings.TrimSpace(p.RecipientContactID),
		Label:              p.Label,
	}
	if p.ExpiresInDays != 0 {
		if p.ExpiresInDays < 1 || p.ExpiresInDays > 366 {
			return NewTextErrorResponse("Invalid expires_in_days: 1 to 366, or omit it for no expiry. Nothing was saved.")
		}
		at := time.Now().UTC().Add(time.Duration(p.ExpiresInDays) * 24 * time.Hour)
		in.ExpiresAt = &at
	}
	l, err := svc.CreateShareLink(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, "No such item or asset in this organization, or GTM is not available for it.", true)
	}
	out := gtmShareLinkView{
		ID: l.ID, URL: l.URL,
		Status:     strings.TrimPrefix(string(l.Status), "GTM_SHARE_LINK_STATUS_"),
		TargetKind: strings.TrimPrefix(string(l.TargetKind), "GTM_SHARE_TARGET_KIND_"),
		Recipient:  l.RecipientLabel, Revision: l.Revision, Note: gtmShareLinkNote,
	}
	if l.ExpiresAt != nil {
		out.ExpiresAt = l.ExpiresAt.Format(time.RFC3339)
	}
	return gtmJSON(out)
}

func NewCreateGtmShareLinkTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolCreateGtmShareLink, createGtmShareLinkDescription, createGtmShareLink)
}

func (f *ToolsFactory) CreateGtmShareLink() Tool {
	return NewCreateGtmShareLinkTool(f.store(), f.gtm())
}
