// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
)

// Who drafted an item: the chat an agent created it in and the saved workflow
// that chat ran, recorded once by CreateItem (gtm_items.created_chat_id,
// created_workflow_id) and shown to a reader only as far as they may see each.

// ItemDrafter is the agent that drafted an item, as one reader may see it.
type ItemDrafter struct {
	// WorkflowID and the rest of the workflow are "" when it ran as no saved
	// workflow, or as one the reader may not be told of.
	WorkflowID      string
	WorkflowName    string
	WorkflowSlug    string
	WorkflowOwnerID string
	// ChatID is the run; "" when the reader may not open it, or it is gone.
	ChatID string
}

// draftedIn is the chat an agent acts in and the saved workflow it runs. It
// never fails a save: a workflow that cannot be read is left out.
func (s *service) draftedIn(ctx context.Context, actor Actor) (chatID, workflowID string) {
	if actor.Person() || actor.ChatID == "" {
		return "", ""
	}
	if s.workflows == nil {
		return actor.ChatID, ""
	}
	workflowID, err := s.workflows.OfChat(ctx, actor.ChatID)
	if err != nil {
		s.log.WarnContext(ctx, "gtm: reading the workflow that drafts an item failed", "chat_id", actor.ChatID, "error", err)
		return actor.ChatID, ""
	}
	return actor.ChatID, workflowID
}

// ItemDrafter implements Service. What cannot be read is left out: it is
// context beside the item, never a reason the item does not open.
func (s *service) ItemDrafter(ctx context.Context, actor Actor, itemID string) (ItemDrafter, error) {
	item, err := s.GetItem(ctx, actor, GetItemInput{ID: itemID})
	if err != nil {
		return ItemDrafter{}, err
	}
	var out ItemDrafter
	if s.workflows == nil || item.CreatedChatID == "" {
		return out, nil
	}
	if item.CreatedWorkflowID != "" {
		w, err := s.draftingWorkflow(ctx, actor, item)
		switch {
		case err == nil:
			out.WorkflowID, out.WorkflowName, out.WorkflowSlug, out.WorkflowOwnerID = w.ID, w.Name, w.Slug, w.OwnerID
		case !errors.Is(err, ErrNotFound):
			s.log.WarnContext(ctx, "gtm: reading the workflow that drafted an item failed", "item_id", item.ID, "error", err)
		}
	}
	open, err := s.workflows.CanOpenChat(ctx, actor.UserID, item.CreatedChatID)
	if err != nil {
		s.log.WarnContext(ctx, "gtm: reading the chat that drafted an item failed", "item_id", item.ID, "error", err)
	}
	if open {
		out.ChatID = item.CreatedChatID
	}
	return out, nil
}

// draftingWorkflow is the workflow that drafted item, for a reader who may
// read it, or whose campaign's links already name it (ListCampaignWorkflows);
// else ErrNotFound.
func (s *service) draftingWorkflow(ctx context.Context, actor Actor, item Item) (WorkflowInfo, error) {
	w, err := s.workflows.Get(ctx, actor.UserID, item.CreatedWorkflowID)
	if !errors.Is(err, ErrNotFound) || item.CampaignID == "" {
		return w, err
	}
	if _, err := s.store.GetCampaignWorkflow(ctx, actor.OrgID, item.CampaignID, item.CreatedWorkflowID); err != nil {
		return WorkflowInfo{}, err
	}
	known, err := s.workflows.Describe(ctx, actor.OrgID, []string{item.CreatedWorkflowID})
	if err != nil {
		return WorkflowInfo{}, err
	}
	w, ok := known[item.CreatedWorkflowID]
	if !ok {
		return WorkflowInfo{}, ErrNotFound
	}
	return w, nil
}
