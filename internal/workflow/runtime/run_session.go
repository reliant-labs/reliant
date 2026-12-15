// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/auth"
)

// The run's session: the chat owner's sign-in its activities act as the user
// with (RuntimeContext.UserJWT; workers hydrate auth.GetUserJWT from it).
//
// A run captures the owner's JWT when it starts. A Supabase session lasts an
// hour, a run can last all day, and tools that act as the user (manage_change,
// manage_machine, the secret listing) refused once it expired, telling the
// user to send a message to refresh it — which did nothing while the run was
// still going: the message went to the mailbox and the run kept the token it
// started with (prod, 2026-12-15). Now every way the owner reaches a running
// run carries their current token: the doorbell of a message queued to a
// running thread (threadwake.Signal.UserJWT) and the answer to a question or
// the decision on an approval card (auth.SessionSignalKey). The run keeps the
// newer of what it holds and what it is offered (auth.NewerJWT), and every
// activity built afterwards carries it.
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

// offer gives the run the owner's session token a signal carried. The run
// keeps whichever of it and the one it holds lasts longer. A blank token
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
	s.root.UserJWT = auth.NewerJWT(s.root.UserJWT, token)
}

// offerFromSignal offers the token a map signal payload carries under
// auth.SessionSignalKey (a question's answer, an approval card's decision).
func (s *runSession) offerFromSignal(ctx workflow.Context, signalData map[string]interface{}) {
	token, _ := signalData[auth.SessionSignalKey].(string)
	s.offer(ctx, token)
}

// newest is the session an activity built now should carry, given the one
// its execution context holds: the run's, when that lasts longer.
func (s *runSession) newest(held string) string {
	if s == nil {
		return held
	}
	return auth.NewerJWT(held, s.root.UserJWT)
}
