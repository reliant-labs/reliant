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

// Whose turn came last is the owner's SEND against a member's DELIVERY or
// answer: an owner's message ends a member's span only if the owner sent it
// after the member's turn, whenever it was delivered; a member's message
// counts from its delivery, whatever the owner sent between its send and its
// delivery; a tie, or an owner's row with no send time, is the member's.
// Each sequence is written as the send path and the drain write it: a direct
// send's created_at and sent_at are the send, a drained row's created_at is
// the delivery and its sent_at the queue time (nil from an older worker).
func TestLatestHumanTurnAuthor_TurnOrder(t *testing.T) {
	ctx := context.Background()
	at := func(minutes int) *time.Time { v := t0.Add(time.Duration(minutes) * time.Minute); return &v }
	type step struct {
		member, answer bool       // a member's message, or a member's bare answer (at created)
		created        *time.Time // the delivery: created_at, or the answer's resolved_at
		sent           *time.Time // the send (sent_at); nil for none
	}
	for n, tc := range []struct {
		name  string
		steps []step
		want  string
	}{
		// The review's sequence: the owner queues a message, a member then
		// answers a question with a bare Continue, the owner's message drains.
		{"an owner's message queued before a member's answer and drained after it", []step{
			{created: at(5), sent: at(1)}, {answer: true, created: at(2)},
		}, "dana"},
		// The reverse: a member queues, the owner then sends straight in, the
		// member's message drains: the calls that answer it answer the member.
		{"a member's message queued before an owner's send and delivered after it", []step{
			{created: at(2), sent: at(2)}, {member: true, created: at(3), sent: at(1)},
		}, "dana"},
		{"an owner's message queued after a member's answer ends the span", []step{
			{answer: true, created: at(1)}, {created: at(4), sent: at(2)},
		}, ""},
		{"an owner's message sent straight in after a member's message ends the span", []step{
			{member: true, created: at(1), sent: at(1)}, {created: at(2), sent: at(2)},
		}, ""},
		{"an owner's drained row with no send time does not end the span", []step{
			{member: true, created: at(1), sent: at(1)}, {created: at(3)},
		}, "dana"},
		// Deliberate: drained in one batch, the member's message and the
		// owner's later one keep the span until the owner's next message.
		{"a member's and a later owner's message drained in one batch", []step{
			{member: true, created: at(4), sent: at(1)}, {created: at(4), sent: at(2)},
		}, "dana"},
		{"an owner's send at the instant of a member's delivery", []step{
			{member: true, created: at(3), sent: at(3)}, {created: at(3), sent: at(3)},
		}, "dana"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMsgFixture(t, fmt.Sprintf("chat-order-%d", n))
			user := int32(reliantv1.MessageRole_MESSAGE_ROLE_USER)
			for i, s := range tc.steps {
				if s.answer {
					id := fmt.Sprintf("q-order-%d", i)
					if err := store.InsertQuestion(ctx, f.env.ORM, &core.Question{ID: id, ChatID: f.chat, WorkflowID: f.chat, ThreadID: f.main,
						Status: int(core.QuestionStatusPending), CreatedAt: t0}); err != nil {
						t.Fatalf("question: %v", err)
					}
					if ok, err := store.AnswerPendingQuestion(ctx, f.env.ORM, id, nil, "dana", *s.created); err != nil || !ok {
						t.Fatalf("answer: %v %v", ok, err)
					}
					continue
				}
				author := db.MessageAuthor{Name: "Alex"}
				if s.member {
					author = db.MessageAuthor{UserID: "dana", Name: "Dana"}
				}
				m, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(db.WithMessageAuthor(ctx, author), f.chat, f.main, user, "x", nil, nil, nil)
				if err != nil {
					t.Fatalf("save: %v", err)
				}
				if _, err := f.env.ORM.Exec(ctx, `UPDATE messages SET created_at = $2, sent_at = $3 WHERE id = $1`, m.ID, *s.created, s.sent); err != nil {
					t.Fatalf("place the message: %v", err)
				}
			}
			author, stamped, err := store.LatestHumanTurnAuthor(ctx, f.env.ORM, f.chat)
			if err != nil || !stamped || author != tc.want {
				t.Errorf("latest turn: (%q, %v, %v), want (%q, true)", author, stamped, err, tc.want)
			}
		})
	}
}

// The owner prompted a chat last only by a send the send path checked, with
// no other prompt since; what the owner's own turn led to is no prompt. Each
// row is the columns its writer sets; the owner's send is at minute 2.
func TestOwnerPromptedLast(t *testing.T) {
	ctx := context.Background()
	const (
		user       = int32(reliantv1.MessageRole_MESSAGE_ROLE_USER)
		assistant  = int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT)
		hidden     = int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)
		transcript = int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT)
	)
	named, checked := db.MessageAuthor{Name: "Alex"}, db.MessageAuthor{Name: "Alex", OwnerVerified: true}
	type row struct {
		role     int32
		style    any // display_style
		activity any // activity_id
		sender   core.AgentMessageKind
		author   db.MessageAuthor
		created  int // minutes after t0
	}
	for n, tc := range []struct {
		name  string
		owner db.MessageAuthor // the zero author: the owner never wrote
		row   row
		want  bool
	}{
		{"a machine's send after the owner's", checked, row{role: user, created: 3}, false},
		{"at the same instant", checked, row{role: user, created: 2}, false},
		{"before the owner's", checked, row{role: user, created: 1}, true},
		{"the owner never wrote", db.MessageAuthor{}, row{role: user, created: 3}, false},
		{"another run's message", checked, row{role: user, sender: core.AgentMessageKindRunMessage, created: 3}, false},
		{"the chat's own agent's message", checked, row{role: user, sender: core.AgentMessageKindMessage, created: 3}, true},
		{"a wait's result", checked, row{role: user, sender: core.AgentMessageKindWaitResult, created: 3}, true},
		{"a workflow step's message", checked, row{role: user, activity: "wf-run-5", created: 3}, true},
		{"a message for the model alone", checked, row{role: user, style: hidden, created: 3}, true},
		{"a voice call's line", checked, row{role: user, style: transcript, created: 3}, true},
		// Releases before owner_verified name the owner on a machine's send.
		{"an older release's owner-named send after it", checked, row{role: user, author: named, created: 3}, false},
		{"an older release's owner-named send before it", checked, row{role: user, author: named, created: 1}, true},
		{"only an older release's owner-named send", named, row{role: assistant, created: 3}, false},
		{"a member's message", checked, row{role: user, author: db.MessageAuthor{UserID: "dana", Name: "Dana"}, created: 3}, false},
		{"the owner's own next message", checked, row{role: user, author: checked, created: 3}, true},
		{"the model's reply", checked, row{role: assistant, created: 3}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMsgFixture(t, fmt.Sprintf("chat-owner-last-%d", n))
			save := func(c context.Context, role int32) string {
				t.Helper()
				m, err := messagewrite.Over(f.env.Repo).SaveMessageToThread(c, f.chat, f.main, role, "x", nil, nil, nil)
				if err != nil {
					t.Fatalf("save: %v", err)
				}
				return m.ID
			}
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := f.env.ORM.Exec(ctx, query, args...); err != nil {
					t.Fatalf("place the message: %v", err)
				}
			}
			if tc.owner != (db.MessageAuthor{}) {
				// Delivered late, at minute 5: the send is what counts.
				id := save(db.WithMessageAuthor(ctx, tc.owner), user)
				exec(`UPDATE messages SET sent_at = $2, created_at = $3 WHERE id = $1`, id, t0.Add(2*time.Minute), t0.Add(5*time.Minute))
			}
			c := db.WithMessageAuthor(ctx, tc.row.author)
			if tc.row.sender != core.AgentMessageKindUnspecified {
				c = db.WithMessageOrigin(ctx, db.MessageOrigin{ThreadID: f.spawn, Kind: tc.row.sender})
			}
			id := save(c, tc.row.role)
			exec(`UPDATE messages SET created_at = $2, display_style = $3, activity_id = $4 WHERE id = $1`,
				id, t0.Add(time.Duration(tc.row.created)*time.Minute), tc.row.style, tc.row.activity)
			if got, err := store.OwnerPromptedLast(ctx, f.env.ORM, f.chat); err != nil || got != tc.want {
				t.Errorf("got (%v, %v), want %v", got, err, tc.want)
			}
		})
	}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
