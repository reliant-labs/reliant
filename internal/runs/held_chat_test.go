// Copyright (c) 2027 Reliant Labs
package runs

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/serviceerror"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db"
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

// A held chat's compaction is cancelled, also when its row cannot be read. One
// that has ended, or that Temporal does not know, is no error.
func TestCancelCompaction(t *testing.T) {
	t.Parallel()
	compaction := core.CompactionWorkflowID("chat-1")
	for name, tc := range map[string]struct {
		row       *db.Workflow
		rowErr    error
		cancelErr error
		cancelled bool
		fails     bool
	}{
		"under way":             {row: &db.Workflow{ID: compaction, Status: db.Active()}, cancelled: true},
		"ended":                 {row: &db.Workflow{ID: compaction, Status: db.Completed()}},
		"there never was one":   {rowErr: svcerr.NotFound("workflow")},
		"its row is unreadable": {rowErr: errors.New("connection reset"), cancelled: true},
		"gone from Temporal":    {row: &db.Workflow{ID: compaction, Status: db.Active()}, cancelErr: serviceerror.NewNotFound("gone"), cancelled: true},
		"Temporal is away":      {row: &db.Workflow{ID: compaction, Status: db.Active()}, cancelErr: errors.New("away"), cancelled: true, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, temporal, svc, _ := cancelFixture(t)
			repo.workflow, repo.workflowErr, temporal.cancelErr = tc.row, tc.rowErr, tc.cancelErr
			err := svc.CancelCompaction(context.Background(), "chat-1")
			assert.Equal(t, tc.fails, err != nil, "%v", err)
			var want []string
			if tc.cancelled {
				want = []string{compaction}
			}
			assert.Equal(t, want, temporal.cancelled)
		})
	}
}
