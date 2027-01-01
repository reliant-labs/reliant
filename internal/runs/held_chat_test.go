// Copyright (c) 2027 Reliant Labs
package runs

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A resume refused because the chat is held, or may be, is an error. Answered
// as "needs a restart", the caller would go on to start a fresh run.
func TestResume_HeldChatIsNoRestart(t *testing.T) {
	t.Parallel()
	for name, refusal := range map[string]*chathold.Error{
		"held":       {Holds: []core.ChatHold{{Reason: core.ChatHoldOrgSuspended}}},
		"unreadable": {Err: errors.New("connection reset")},
	} {
		for how, resume := range map[string]func(*Service) (ResumeOutcome, error){
			"Resume": func(s *Service) (ResumeOutcome, error) { return s.Resume(context.Background(), "chat-1", nil) },
			"ResumeInterrupted": func(s *Service) (ResumeOutcome, error) {
				return s.ResumeInterrupted(context.Background(), "chat-1", nil)
			},
			"ResumeViaSignal": func(s *Service) (ResumeOutcome, error) {
				return s.ResumeViaSignal(context.Background(), ResumeViaSignalInput{ChatID: "chat-1", WorkflowID: "chat-1", TargetWorkflowID: "chat-1", SignalName: "signal.question.q"})
			},
		} {
			t.Run(how+" "+name, func(t *testing.T) {
				t.Parallel()
				_, _, pause, svc := fixture(t)
				pause.resumeErr, pause.interruptedErr, pause.signalErr = refusal, refusal, refusal

				outcome, err := resume(svc)

				require.Error(t, err)
				assert.True(t, chathold.Refused(err))
				assert.Zero(t, outcome.Kind, "no outcome beside the refusal")
			})
		}
	}
}
