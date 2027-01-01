// Copyright (c) 2026 Reliant Labs

package tools

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/threads"
)

// A chat stores a tool call's arguments and its result's text, not the
// result's metadata, so the web app's cards for draft_automation, start_run and
// get_run read those two. testdata/chat_cards.json is what both sides are held
// to: here that the tools produce it, in the web app's chatCards.contract.test.ts
// that the cards read it.
func TestChatCardsCorpus(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/chat_cards.json")
	require.NoError(t, err)
	var corpus struct {
		Drafts []struct {
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
			Draft json.RawMessage `json:"draft"`
		} `json:"drafts"`
		Started []struct {
			AlreadyStarted bool   `json:"already_started"`
			RunID          string `json:"run_id"`
			Text           string `json:"text"`
		} `json:"started"`
		Read struct {
			RunID     string `json:"run_id"`
			Title     string `json:"title"`
			State     string `json:"state"`
			TextStart string `json:"text_start"`
		} `json:"read"`
	}
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Drafts)
	require.NotEmpty(t, corpus.Started)

	for _, c := range corpus.Drafts {
		t.Run("draft: "+c.Name, func(t *testing.T) {
			t.Parallel()
			resp, err := NewDraftAutomationTool().Run(callerRC("caller", "tc"), ToolCall{ID: "tc", Name: ToolDraftAutomation, Input: string(c.Input)})
			require.NoError(t, err)
			require.False(t, resp.IsError, resp.Content)
			var meta DraftAutomationMetadata
			require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
			got, want := &pb.AutomationDraft{}, &pb.AutomationDraft{}
			require.NoError(t, protojson.Unmarshal(meta.Draft, got))
			require.NoError(t, protojson.Unmarshal(c.Draft, want))
			require.True(t, proto.Equal(want, got), "want %v\ngot  %v", want, got)
		})
	}

	for _, c := range corpus.Started {
		require.Equal(t, c.Text, startedRunResponse(StartedRun{ChatID: c.RunID, AlreadyStarted: c.AlreadyStarted}).Content)
	}

	root := "root"
	repo := &MockgetRunStore{CountUnreadRunMessagesFunc: noUnreadRunMessages}
	repo.GetChatFunc = func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "owner", Title: corpus.Read.Title, WorkflowID: &root,
			RootStatus: db.WorkflowStatus{State: db.WorkflowStateActive}}, nil
	}
	repo.GetLatestContextWindowFunc = func(context.Context, string) (*db.ContextWindow, error) {
		return nil, svcerr.NotFound("context window")
	}
	repo.ListRunNodeExecutionsFunc = func(context.Context, string, int) ([]*db.StepExecution, error) { return nil, nil }
	resp, err := (&getRunTool{repo: repo, threads: threads.New(threads.Deps{Repo: repo})}).Execute(callerRC("caller", "tc"), GetRunParams{RunID: corpus.Read.RunID})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, corpus.Read.TextStart)
	require.Equal(t, corpus.Read.TextStart, resp.Content[:len(corpus.Read.TextStart)])
}
