// Copyright (c) 2026 Reliant Labs

package email

import (
	"context"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// The send_gtm_email tool (internal/llm/tools) cannot import this package's
// types (this package reaches internal/llm/tools through the Gmail
// integration's poller), so it calls Approver through these two methods,
// which take and return only gtm types and primitives. It holds them behind
// an interface of its own that *Approver satisfies.
//
// Errors are returned as Prepare and Execute return them, unwrapped: the
// tool wraps them (tools.RefuseActivation in PrepareAutomation).

// PrepareSend is PrepareFor for item itemID at expectedRevision in run's
// call: the title and hash for the tool's ActivationPreview{Title, Hash},
// and whether the owner's card is needed (false when an auto-send rule
// covers it). The hash is opaque (CardHash); the runtime hands a card's back
// as the approved hash, and an auto-send's is bound server-side.
func (a *Approver) PrepareSend(ctx context.Context, actor gtm.Actor, itemID string, expectedRevision int32, unattended bool, run gtm.EmailRun) (title, hash string, needsApproval bool, err error) {
	card, err := a.PrepareFor(ctx, actor, SendRequest{ItemID: itemID, ExpectedRevision: expectedRevision}, unattended, run)
	if err != nil {
		return "", "", false, err
	}
	if card.Auto != nil {
		return card.Auto.Text + ". " + card.Title, card.Hash, false, nil
	}
	return card.Title, card.Hash, true, nil
}

// SendApproved is ExecuteText for item itemID at expectedRevision, from run:
// the sent item and, for an auto-send, the approver-of-record line.
func (a *Approver) SendApproved(ctx context.Context, actor gtm.Actor, itemID string, expectedRevision int32, run gtm.EmailRun) (gtm.Item, string, error) {
	return a.ExecuteText(ctx, actor, SendRequest{ItemID: itemID, ExpectedRevision: expectedRevision}, run)
}
