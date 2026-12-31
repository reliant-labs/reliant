// Copyright (c) 2025 Reliant Labs

// Package threadwake defines the wire contract for the thread-wake doorbell:
// the signal a sender rings when it has done something a parked agent thread
// needs to react to, so a thread waiting on its background spawns wakes up
// instead of sleeping until a sub-agent happens to finish.
//
// It is its own package, holding nothing but a constant and a struct, because
// both ENDS of the signal need it and they sit on opposite sides of an import
// edge. The receiver is internal/workflow/runtime; the senders are
// the chat handlers (internal/handlers/chat) and (via internal/temporal) internal/llm/tools, which
// runtime itself imports. Defining the contract in runtime therefore creates a
// cycle as soon as a sender needs it — including a test-only cycle, which is
// how this was first caught.
//
// A leaf package with no project imports can be depended on from anywhere, and
// keeps the signal name and payload in ONE place. Two spellings of a signal
// name that must match exactly is a silent-failure bug: the sender succeeds,
// the receiver never hears it, and the message just arrives late.
//
// # Why this is not called mailboxsignal any more
//
// It was, and the name described the only sender it had: a row queued into
// agent_messages. But the gate it wakes has nothing to do with mailboxes — it
// is a loop that cannot take another turn — and a USER message saved to
// `messages` needs exactly the same wake for exactly the same reason. Under
// the old name a user message could only be delivered by re-purposing a signal
// whose contract said "a mailbox row exists", which was false. Naming the
// signal after the effect (wake this thread) rather than one of its causes is
// what lets both senders be honest; Reason records which cause it was.
package threadwake

import (
	"context"
	"time"
)

// SignalName is the Temporal signal a sender rings to wake a parked thread.
// Changing it breaks delivery silently — a signal to a name nothing listens on
// is not an error — so it is defined once and shared.
const SignalName = "thread_wake"

// Reason records WHY a thread was woken. It is diagnostic, not dispatch: the
// receiver's behavior is identical for every reason (wake the thread; let it
// take a normal turn, which drains the mailbox and re-reads history). It
// exists so a log line, and anyone reading the gate, can tell the two senders
// apart instead of inferring it from which code path was live.
type Reason string

const (
	// ReasonMailbox is a row queued into agent_messages — spawn_send, a
	// human addressing a thread through SendAgentMessage, or a SendMessage
	// to a thread whose run is live (queued rather than written into
	// history, so it cannot land before the reply of a turn in flight), or
	// to a paused run whose thread already had messages queued (queued
	// behind them, so it is not read before what was typed first). The
	// message body lives in the mailbox and is delivered by the drain.
	ReasonMailbox Reason = "mailbox"

	// ReasonUserMessage is a user message saved to `messages` on a thread
	// that is about to take a turn: a paused run SendMessage just resumed,
	// whose thread had nothing queued. The message is already
	// in history, and the wake is what releases a loop parked on its
	// background spawns, which resuming alone does not.
	ReasonUserMessage Reason = "user_message"
)

// Signal names the thread to wake, and why.
//
// Deliberately carries no message body. This is a doorbell, not a delivery
// mechanism: whatever the thread needs to see is already durable (a mailbox
// row, or a saved message) and is read from the database when the woken thread
// takes its turn. That keeps the database the single source of truth and makes
// a dropped or duplicated signal harmless — a duplicate finds nothing new to
// do, and a drop degrades to the old next-boundary behavior rather than losing
// anything.
//
// Thread is the RECIPIENT and is load-bearing. Every thread in a chat is
// driven by one Temporal execution (a spawn is a goroutine inside its parent,
// not an execution of its own), so the signal is always addressed to the
// chat's workflow and this field is the only thing that selects which thread's
// gate actually wakes. A signal naming a sub-thread must not wake its parent.
//
// FromUser marks input a person sent (SendMessage, SendAgentMessage), as
// opposed to another agent (spawn_send) or another run (send_to_run). Unlike
// Reason it IS dispatch: a thread waiting on the user's answer to an ask_user
// question stops waiting for the user's own new input, and keeps waiting
// through anyone else's; and the user's input resumes the chat's stopped
// sub-agents. A signal from before the field existed decodes as false.
//
// UserJWT is the chat owner's current session token when the owner is the
// one whose input rang the doorbell (auth.OwnerSession), so a long run's
// later activities act as the user with it instead of with the token the run
// started with, which expires after an hour. The run keeps the owner's
// session that lasts longer, and never another user's (auth.NewerJWT).
// Empty for anyone else's input, an
// agent's, and every signal from before the field existed. Never log it.
//
// KeepsRunIdentity marks input that is no person's: another run's message
// (send_to_run), another agent's of the same chat (spawn_send), and the result
// of a wait (wait_for) the run's automation registered, with no person's turn
// in the chat since. A run continued for nothing else keeps the acting identity
// it had, instead of the owner's (runtime late_wake.go). It names no identity,
// so it cannot give a run one. A signal from before the field existed decodes
// as false.
//
// FromOwnAgent marks a message one of the run's own agents sent another
// (spawn_send). A run whose root agent ended on its budget does not continue
// for it: the fresh run would have a fresh budget (runtime loop_budget.go). A
// signal from before the field existed decodes as false.
//
// ContinuesRun marks input the run itself must act on even when no agent of it
// reads the thread: the answer to a question a workflow node asked with
// on_answer: continue. A root run that ends without an agent loop having read
// it continues as a fresh run (runtime late_wake.go), for any workflow shape.
// A signal from before the field existed decodes as false.
//
// LeavesUnattended marks input in an automation's chat that its owner did not
// send in person: the command-line login's, a chat member's, an end user's. A
// run that continues for a question's answer is unattended unless some of its
// unread input is a person's without the mark (runtime late_wake.go), as is
// one started for the same answer once the run has ended. A signal from before
// the field existed decodes as false.
//
// OwnerPresent marks input for which a run started once this one has ended
// would be attended: the owner's in person, or a person's or the command-line
// login's in a chat the owner has written in. An unattended run that continues
// for it is attended too (runtime late_wake.go). It is not the opposite of
// LeavesUnattended: a signal from before the field existed decodes as false,
// and so leaves the run as it was.
type Signal struct {
	Thread           string `json:"thread,omitempty"`
	Reason           Reason `json:"reason,omitempty"`
	FromUser         bool   `json:"from_user,omitempty"`
	KeepsRunIdentity bool   `json:"keeps_run_identity,omitempty"`
	FromOwnAgent     bool   `json:"from_own_agent,omitempty"`
	ContinuesRun     bool   `json:"continues_run,omitempty"`
	LeavesUnattended bool   `json:"leaves_unattended,omitempty"`
	OwnerPresent     bool   `json:"owner_present,omitempty"`
	UserJWT          string `json:"user_jwt,omitempty"`
}

// noYieldKey marks a context whose doorbells must not end a blocking
// question's wait (WithoutQuestionYield).
type noYieldKey struct{}

// WithoutQuestionYield marks ctx so the doorbells a send rings under it say
// FromUser false: they wake the thread like any mail, but a thread parked on
// a blocking ask_user keeps waiting on it, as for spawn_send.
//
// The answer to an async question is the user's input, but it answers THAT
// question, not the one its thread may now be parked on. Ringing the user's
// doorbell would end that wait with the question closed unanswered and make
// the agent ask again (research/ASYNC_ASK_USER.md). It is a context value
// rather than an rpc field because only an in-process caller (the question
// service) may ask for it: a client sending a message is the user, and its
// message always yields.
func WithoutQuestionYield(ctx context.Context) context.Context {
	return context.WithValue(ctx, noYieldKey{}, true)
}

// YieldsQuestions reports whether a doorbell rung under ctx should end a
// blocking question's wait: true unless WithoutQuestionYield marked it.
func YieldsQuestions(ctx context.Context) bool {
	noYield, _ := ctx.Value(noYieldKey{}).(bool)
	return !noYield
}

// keepIdentityKey marks a context whose doorbells keep the run's acting
// identity (WithRunIdentity).
type keepIdentityKey struct{}

// WithRunIdentity marks ctx so the doorbells rung under it say
// KeepsRunIdentity. Only a wait's delivery may ask for it (chat
// DeliverWaitResult), so, like WithoutQuestionYield, it is a context value no
// client can set.
func WithRunIdentity(ctx context.Context) context.Context {
	return context.WithValue(ctx, keepIdentityKey{}, true)
}

// KeepsRunIdentity reports whether WithRunIdentity marked ctx.
func KeepsRunIdentity(ctx context.Context) bool {
	keep, _ := ctx.Value(keepIdentityKey{}).(bool)
	return keep
}

// continuesRunKey marks a context whose send must be acted on by the run
// (WithRunContinuation).
type continuesRunKey struct{}

// WithRunContinuation marks ctx as the delivery of a node question's answer
// (ask_question on_answer: continue): the send goes to the chat's main thread
// whatever agents are running, a run that is not live is followed by a fresh
// one (workflow.continuation), and the doorbells rung under it say
// ContinuesRun. Only the question service's in-process delivery asks for it, so
// it is a context value no client can set. asker is what the question keeps of
// the run that asked it.
func WithRunContinuation(ctx context.Context, asker Asker) context.Context {
	return context.WithValue(ctx, continuesRunKey{}, asker)
}

// ContinuesRun reports whether WithRunContinuation marked ctx.
func ContinuesRun(ctx context.Context) bool {
	_, continues := ctx.Value(continuesRunKey{}).(Asker)
	return continues
}

// Asker is the run that asked the question whose answer is being delivered: an
// unattended run that continues for the answer acts as it did. The zero value
// says nothing about it.
type Asker struct {
	// AskedAt is when the question was asked.
	AskedAt time.Time
	// Identified says that ActingIdentity and Automation were recorded with
	// the question. They were not for one asked before the server did that.
	Identified bool
	// ActingIdentity is who the run acted as, "" for its owner, and Automation
	// the automation it belonged to, if any.
	ActingIdentity, Automation string
}

// AskerFrom is the asker WithRunContinuation put on ctx.
func AskerFrom(ctx context.Context) Asker {
	asker, _ := ctx.Value(continuesRunKey{}).(Asker)
	return asker
}

// AnswerReceipt is what the delivery of a node question's answer
// (WithRunContinuation) keeps with the debt to send it, so that sending it
// again never starts a second run for it. A run is offered the answer, by
// being woken or started, only after the answer's message is written.
type AnswerReceipt interface {
	// Offered is the chat's run as the message was last offered to one, ""
	// when there was none, and whether it has been offered. A different run
	// found later started with the message already there, and reads it.
	Offered() (runID string, ok bool)
	// Offer records runID as that run: before a run is started, and after
	// one has been woken.
	Offer(ctx context.Context, runID string) error
	// Withdraw forgets the offer: the message is queued again, read by
	// nothing.
	Withdraw(ctx context.Context) error
}

type answerReceiptKey struct{}

// WithAnswerReceipt puts receipt on ctx for the send that delivers the answer.
func WithAnswerReceipt(ctx context.Context, receipt AnswerReceipt) context.Context {
	return context.WithValue(ctx, answerReceiptKey{}, receipt)
}

// AnswerReceiptFrom is the receipt WithAnswerReceipt put on ctx, nil for none.
func AnswerReceiptFrom(ctx context.Context) AnswerReceipt {
	receipt, _ := ctx.Value(answerReceiptKey{}).(AnswerReceipt)
	return receipt
}
