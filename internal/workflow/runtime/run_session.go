// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/auth"
)

// The run's session: the chat owner's sign-in its activities act as the user
// with (RuntimeContext.UserJWT; activities read it with auth.SessionFor).
//
// A run captures the owner's JWT when it starts. A Supabase session lasts an
// hour, a run can last all day, and tools that act as the user (manage_change,
// manage_machine, the secret listing) refused once it expired, telling the
// user to send a message to refresh it — which did nothing while the run was
// still going: the message went to the mailbox and the run kept the token it
// started with (prod, 2026-12-15). Now every way the owner reaches a running
// run carries their current token: the doorbell of a message queued to a
// running thread (threadwake.Signal.UserJWT), the capacity wake of Resume and
// "Retry now" (capacitywake.Signal.UserJWT), and the answer to a question, the
// decision on an approval card and the resume of a paused run
// (auth.SessionSignalKey). Every activity built afterwards carries it.
//
// The session is the chat OWNER's: tools that act as the user act as the
// owner (workers file RuntimeContext.UserJWT under chat.UserID). A run a chat
// member started holds the member's token from its start; the owner's next
// token replaces it, and no other user's is ever taken (auth.NewerJWT, which
// otherwise keeps the one that lasts longer). The run learns its owner from
// its root load (LoadedWorkflow.OwnerUserID); a run whose load predates that
// keeps the rule it had: the newer of two tokens of the subject it holds.
//
// The token is held on the run's ROOT execution context: every node, thread,
// inline child and spawned sub-agent of the run reads it through the workflow
// context (each executes under one derived from the root's), and a
// continue-as-new hands the root context — so the newest token — to its
// successor.

// runSessionChangeID gates taking a session from a signal. Taking one changes
// only the inputs of later activities, but a history recorded before it
// replays without, so each offer asks under its own number until one says
// yes (as ChildWorkflowTracker.providerVersion does): a run that replayed an
// offer from before the gate still takes the ones after it.
const runSessionChangeID = "run-session-from-signal"

// runSession is the run's session holder (withRunSession).
type runSession struct {
	root *ExecutionContext
	// owner is the chat owner's user id, the only subject the run's session
	// may be (ownedBy); "" when the run's load did not name it.
	owner string
	// offers numbers the offers made, for their version checks; enabled is
	// set once one of them said yes.
	offers  int
	enabled bool
}

type runSessionKey struct{}

// withRunSession installs the run's session holder on root, the run's root
// execution context. A context value is no command: safe for every history.
func withRunSession(ctx workflow.Context, root *ExecutionContext) workflow.Context {
	if root == nil {
		return ctx
	}
	return workflow.WithValue(ctx, runSessionKey{}, &runSession{root: root})
}

// runSessionFrom is the run's session holder, nil outside a run (a test that
// drives one piece of the runtime alone).
func runSessionFrom(ctx workflow.Context) *runSession {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(runSessionKey{}).(*runSession)
	return s
}

// ownedBy records the chat's owner, from the run's root load: a recorded
// activity result, so replay sees the same value.
func (s *runSession) ownedBy(owner string) {
	if s != nil {
		s.owner = owner
	}
}

// offer gives the run the owner's session token a signal carried. The run
// keeps it or the one it holds by auth.NewerJWT. A blank token
// offers nothing and asks no version.
func (s *runSession) offer(ctx workflow.Context, token string) {
	if s == nil || token == "" {
		return
	}
	s.offers++
	if !s.enabled {
		if workflow.GetVersion(ctx, fmt.Sprintf("%s/%d", runSessionChangeID, s.offers), workflow.DefaultVersion, 1) == workflow.DefaultVersion {
			return
		}
		s.enabled = true
	}
	s.root.UserJWT = auth.NewerJWT(s.owner, s.root.UserJWT, token)
}

// offerFromSignal offers the token a map signal payload carries under
// auth.SessionSignalKey (a question's answer, an approval card's decision).
func (s *runSession) offerFromSignal(ctx workflow.Context, signalData map[string]interface{}) {
	token, _ := signalData[auth.SessionSignalKey].(string)
	s.offer(ctx, token)
}

// held is the session the run holds now, "" for none. What wakes or checks the
// run's machine carries it in its own input ("user_jwt", left out when there is
// none): those activities take no RuntimeContext.
func (s *runSession) held() string {
	if s == nil {
		return ""
	}
	return s.root.UserJWT
}

// newest is the session an activity built now should carry, given the one
// its execution context holds: the run's, when auth.NewerJWT prefers it.
func (s *runSession) newest(held string) string {
	if s == nil {
		return held
	}
	return auth.NewerJWT(s.owner, held, s.root.UserJWT)
}
