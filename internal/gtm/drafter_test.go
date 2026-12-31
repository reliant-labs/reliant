// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestItemDrafter(t *testing.T) {
	mate := Actor{UserID: "u-mate", OrgID: orgA, Kind: ActorPerson}
	setup := func(t *testing.T) *workflowFixture {
		t.Helper()
		f := newWorkflowFixture(t)
		f.cat.chats = map[string]string{"chat-1": "wf-mine"}
		f.cat.openTo = map[string]string{"chat-1": person.UserID}
		return f
	}
	create := func(t *testing.T, f *workflowFixture, a Actor, campaignID string) Item {
		t.Helper()
		it, err := f.svc.CreateItem(ctx(), a, CreateItemInput{Format: FormatShortPost, Title: "Post", CampaignID: campaignID})
		require.NoError(t, err)
		return it
	}
	drafter := func(t *testing.T, f *workflowFixture, a Actor, id string) ItemDrafter {
		t.Helper()
		by, err := f.svc.ItemDrafter(ctx(), a, id)
		require.NoError(t, err)
		return by
	}
	mine := ItemDrafter{WorkflowID: "wf-mine", WorkflowName: "Prospects", WorkflowSlug: "prospects", WorkflowOwnerID: person.UserID, ChatID: "chat-1"}

	t.Run("the owner sees the workflow and the run", func(t *testing.T) {
		f := setup(t)
		it := create(t, f, agent, "")
		assert.Equal(t, mine, drafter(t, f, person, it.ID))
	})

	t.Run("it stays what drafted it after the chat runs another workflow and a person edits", func(t *testing.T) {
		f := setup(t)
		it := create(t, f, agent, "")
		f.cat.chats["chat-1"] = "wf-mate"
		title := "Edited"
		_, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Title: &title})
		require.NoError(t, err)
		assert.Equal(t, mine, drafter(t, f, person, it.ID))
	})

	t.Run("a teammate is told a private workflow only where its campaign links it, and never the run", func(t *testing.T) {
		f := setup(t)
		c := f.campaign(t, person)
		it := create(t, f, agent, c.ID)
		assert.Zero(t, drafter(t, f, mate, it.ID))
		_, err := f.svc.LinkCampaignWorkflow(ctx(), person, LinkCampaignWorkflowInput{CampaignID: c.ID, WorkflowID: "wf-mine", Purpose: WorkflowDrafter})
		require.NoError(t, err)
		want := mine
		want.ChatID = ""
		assert.Equal(t, want, drafter(t, f, mate, it.ID))
		assert.Zero(t, drafter(t, f, mate, create(t, f, agent, "").ID), "another item, in no campaign")
	})

	t.Run("a chat that runs no saved workflow is only a run", func(t *testing.T) {
		f := setup(t)
		f.cat.chats = nil
		assert.Equal(t, ItemDrafter{ChatID: "chat-1"}, drafter(t, f, person, create(t, f, agent, "").ID))
	})

	t.Run("a workflow and a chat that are gone say nothing", func(t *testing.T) {
		f := setup(t)
		it := create(t, f, agent, "")
		delete(f.cat.workflows, "wf-mine")
		f.cat.openTo = nil
		assert.Zero(t, drafter(t, f, person, it.ID))
	})

	t.Run("a person's item has none", func(t *testing.T) {
		f := setup(t)
		it := create(t, f, Actor{UserID: person.UserID, OrgID: orgA, Kind: ActorPerson, ChatID: "chat-1"}, "")
		assert.Empty(t, it.CreatedChatID)
		assert.Zero(t, drafter(t, f, person, it.ID))
	})

	t.Run("a failed read never stops a save or an open", func(t *testing.T) {
		f := setup(t)
		f.cat.chatErr = errors.New("down")
		it := create(t, f, agent, "")
		assert.Equal(t, "chat-1", it.CreatedChatID)
		assert.Zero(t, drafter(t, f, person, it.ID))
	})

	t.Run("another org's item is not found", func(t *testing.T) {
		f := setup(t)
		it := create(t, f, agent, "")
		_, err := f.svc.ItemDrafter(ctx(), Actor{UserID: person.UserID, OrgID: orgB, Kind: ActorPerson}, it.ID)
		require.ErrorIs(t, err, ErrNotFound)
	})
}
