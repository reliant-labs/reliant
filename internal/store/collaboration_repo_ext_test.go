// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/store"
)

// The store half of a chat member's reply (control-plane
// docs/design/chat-collaboration.md §5–§7): authors ride every write, and the
// reads that bound and route a member's messages find them. (Two answers
// racing on one question: store.AnswerPendingQuestion's own tests.)

// A human message saved or queued under an author keeps it: the transcript
// row directly, the mailbox row through the drain; nil stays nil.
func TestMessageAuthor_RoundTrips(t *testing.T) {
	f := newMsgFixture(t, "chat-author")
	ctx := context.Background()
	user := int32(reliantv1.MessageRole_MESSAGE_ROLE_USER)

	member := db.WithMessageAuthor(ctx, db.MessageAuthor{UserID: "dana", Name: " Dana "})
	saved, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(member, f.chat, f.main, user, "hi", nil, nil, nil)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	owner := db.WithMessageAuthor(ctx, db.MessageAuthor{Name: "Alex"})
	ownerMsg, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(owner, f.chat, f.main, user, "mine", nil, nil, nil)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	plain, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(ctx, f.chat, f.main, user, "plain", nil, nil, nil)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	system, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(member, f.chat, f.main, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), "note", nil, nil, nil)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	agent := db.WithMessageOrigin(member, db.MessageOrigin{ThreadID: f.spawn})
	agentMsg, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(agent, f.chat, f.main, user, "from an agent", nil, nil, nil)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	for _, tc := range []struct {
		id         string
		user, name string
	}{
		{saved.ID, "dana", "Dana"},
		{ownerMsg.ID, "", "Alex"},
		{plain.ID, "", ""},
		{system.ID, "", ""},   // only a human message has a human author
		{agentMsg.ID, "", ""}, // an agent's message is the agent's
	} {
		got, err := store.FindMessage(ctx, f.env.ORM, tc.id)
		if err != nil || got == nil {
			t.Fatalf("find %s: %v", tc.id, err)
		}
		if deref(got.AuthorUserID) != tc.user || deref(got.AuthorName) != tc.name {
			t.Errorf("%s: author (%q, %q), want (%q, %q)", tc.id, deref(got.AuthorUserID), deref(got.AuthorName), tc.user, tc.name)
		}
	}

	queued := &db.AgentMessage{ID: "q-1", ChatID: f.chat, FromThreadID: f.main, ToThreadID: f.main,
		Kind: core.AgentMessageKindHumanMessage, Body: "queued", Status: core.AgentMessageStatusQueued, CreatedAt: t0,
		AuthorUserID: strp("dana"), AuthorName: strp("Dana")}
	if err := store.EnqueueAgentMessage(ctx, f.env.ORM, queued); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	once := &db.AgentMessage{ID: "q-2", ChatID: f.chat, FromThreadID: f.main, ToThreadID: f.main,
		Kind: core.AgentMessageKindHumanMessage, Body: "queued once", Status: core.AgentMessageStatusQueued, CreatedAt: t0,
		AuthorUserID: strp("dana"), AuthorName: strp("Dana")}
	if _, err := store.EnqueueAgentMessageOnce(ctx, f.env.ORM, once); err != nil {
		t.Fatalf("enqueue once: %v", err)
	}
	owners := &db.AgentMessage{ID: "q-3", ChatID: f.chat, FromThreadID: f.main, ToThreadID: f.main,
		Kind: core.AgentMessageKindHumanMessage, Body: "the owner's", Status: core.AgentMessageStatusQueued, CreatedAt: t0}
	if err := store.EnqueueAgentMessage(ctx, f.env.ORM, owners); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	for id, want := range map[string][2]string{"q-1": {"dana", "Dana"}, "q-2": {"dana", "Dana"}, "q-3": {"", ""}} {
		got, err := store.GetAgentMessage(ctx, f.env.ORM, id)
		if err != nil || got == nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if deref(got.AuthorUserID) != want[0] || deref(got.AuthorName) != want[1] {
			t.Errorf("%s: author (%q, %q), want %v", id, deref(got.AuthorUserID), deref(got.AuthorName), want)
		}
	}

	n, err := store.CountQueuedHumanMessagesByAuthor(ctx, f.env.ORM, f.chat, "dana")
	if err != nil || n != 2 {
		t.Errorf("dana's queued messages: %d (%v), want 2; the owner's are never counted", n, err)
	}
}

// The chat's latest human turn decides a member's span: a member's message
// or answer opens it, the owner's own message closes it, and unstamped rows
// (the model's, tools', agents', anything before collaboration) never touch
// it. "No turn" and "the owner's turn" are told apart.
func TestLatestHumanTurnAuthor(t *testing.T) {
	f := newMsgFixture(t, "chat-span")
	ctx := context.Background()
	user := int32(reliantv1.MessageRole_MESSAGE_ROLE_USER)
	type turn struct {
		author  string
		stamped bool
	}
	latest := func() turn {
		t.Helper()
		author, stamped, err := store.LatestHumanTurnAuthor(ctx, f.env.ORM, f.chat)
		if err != nil {
			t.Fatalf("latest author: %v", err)
		}
		return turn{author, stamped}
	}
	save := func(c context.Context, role int32) *db.Message {
		t.Helper()
		m, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(c, f.chat, f.main, role, "x", nil, nil, nil)
		if err != nil {
			t.Fatalf("save: %v", err)
		}
		return m
	}
	asked := 0
	// answer answers a fresh question of the chat as answeredBy ("" is the
	// owner's or the system's NULL) at at.
	answer := func(answeredBy string, at time.Time) {
		t.Helper()
		asked++
		id := fmt.Sprintf("q-span-%d", asked)
		if err := store.InsertQuestion(ctx, f.env.ORM, &core.Question{ID: id, ChatID: f.chat, WorkflowID: f.chat, ThreadID: f.main,
			Status: int(core.QuestionStatusPending), CreatedAt: t0}); err != nil {
			t.Fatalf("question: %v", err)
		}
		if ok, err := store.AnswerPendingQuestion(ctx, f.env.ORM, id, nil, answeredBy, at); err != nil || !ok {
			t.Fatalf("answer: %v %v", ok, err)
		}
	}
	owner := db.WithMessageAuthor(ctx, db.MessageAuthor{Name: "Alex"})

	if got := latest(); got != (turn{}) {
		t.Fatalf("an empty chat has no turn: %+v", got)
	}
	answer("", time.Now()) // a question the system or the owner closed: no turn
	if got := latest(); got != (turn{}) {
		t.Fatalf("a NULL answerer is no turn: %+v", got)
	}
	save(owner, user)
	if got := latest(); got != (turn{"", true}) {
		t.Fatalf("the owner's message is the owner's turn, not none: %+v", got)
	}
	save(db.WithMessageAuthor(ctx, db.MessageAuthor{UserID: "dana", Name: "Dana"}), user)
	if got := latest(); got != (turn{"dana", true}) {
		t.Fatalf("after dana's message: %+v", got)
	}
	save(ctx, int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT))
	save(ctx, user) // a workflow's own user-role prompt: unstamped
	if got := latest(); got != (turn{"dana", true}) {
		t.Errorf("unstamped rows ended the span: %+v", got)
	}
	save(owner, user)
	if got := latest(); got != (turn{"", true}) {
		t.Errorf("the owner's message did not end the span: %+v", got)
	}

	// B5: a member's bare answer (no message) opens the span after the
	// owner's message; the owner's own bare answer does not close it; the
	// owner's next message does.
	answer("sam", time.Now())
	if got := latest(); got != (turn{"sam", true}) {
		t.Errorf("a member's bare answer did not open the span: %+v", got)
	}
	answer("", time.Now())
	if got := latest(); got != (turn{"sam", true}) {
		t.Errorf("an answer with no answerer closed the span: %+v", got)
	}
	save(owner, user)
	if got := latest(); got != (turn{"", true}) {
		t.Errorf("the owner's message after a member's answer did not end the span: %+v", got)
	}
}

// A member's answer at the very instant of the owner's message is the
// member's turn: a tie never ends a span.
func TestLatestHumanTurnAuthor_ATieIsTheMembers(t *testing.T) {
	ctx := context.Background()
	user := int32(reliantv1.MessageRole_MESSAGE_ROLE_USER)
	owner := db.WithMessageAuthor(ctx, db.MessageAuthor{Name: "Alex"})
	tie := newMsgFixture(t, "chat-span-tie")
	saved, err := messagewrite.Over(tie.env.Repo).SaveMessageToThread(owner, tie.chat, tie.main, user, "x", nil, nil, nil)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.InsertQuestion(ctx, tie.env.ORM, &core.Question{ID: "q-tie", ChatID: tie.chat, WorkflowID: tie.chat, ThreadID: tie.main,
		Status: int(core.QuestionStatusPending), CreatedAt: t0}); err != nil {
		t.Fatalf("question: %v", err)
	}
	if _, err := store.AnswerPendingQuestion(ctx, tie.env.ORM, "q-tie", nil, "dana", saved.CreatedAt); err != nil {
		t.Fatalf("answer: %v", err)
	}
	if author, stamped, err := store.LatestHumanTurnAuthor(ctx, tie.env.ORM, tie.chat); err != nil || !stamped || author != "dana" {
		t.Errorf("a tie: (%q, %v, %v), want dana's turn", author, stamped, err)
	}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
