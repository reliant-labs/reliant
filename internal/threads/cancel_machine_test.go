// Copyright (c) 2026 Reliant Labs
package threads

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// machineCanceler records which machine each cancel names. A cancel for the
// machine away is answered as the daemon router answers it.
type machineCanceler struct {
	away    string
	asked   []string
	reasons []string
}

func (c *machineCanceler) SendToolExecutionCancel(ctx context.Context, _, _, reason string) error {
	c.reasons = append(c.reasons, reason)
	machine := callmachine.FromContext(ctx)
	c.asked = append(c.asked, machine)
	if machine != "" && machine == c.away {
		return callmachine.ErrNotConnected
	}
	return nil
}

// Pause and interrupt stop a call on the machine its row names. When that
// machine is not connected the row and the result say so for each call, and
// the machine is asked about once, however many calls it runs: each question
// can take the whole liveness timeout, and the user waits for the sum.
func TestCancelToolCalls_GoToTheMachineOfTheCallsRow(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()

	// The daemon and execute_tools tell a user's stop by these texts.
	reasons := map[string]string{"interrupt": "user interrupted the agent", "pause": "user paused the agent"}
	for name, stop := range map[string]func(*Service, interruptFixture) (cancelOutcome, error){
		"interrupt": func(s *Service, fx interruptFixture) (cancelOutcome, error) {
			r, err := s.InterruptThread(ctx, InterruptThreadOpts{UserID: fx.userID, ChatID: fx.chatID, ThreadID: fx.rootThreadID})
			return cancelOutcome(r), err
		},
		"pause": func(s *Service, fx interruptFixture) (cancelOutcome, error) {
			r, err := s.CancelChatToolCalls(ctx, CancelChatToolCallsOpts{UserID: fx.userID, ChatID: fx.chatID})
			return cancelOutcome(r), err
		},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newInterruptFixture(t, repo, "test-user")
			running := func(machine string) string {
				id, now := "toolu_"+uuid.NewString(), time.Now().UTC()
				call := &db.ToolCall{ID: id, ChatID: fx.chatID, ThreadID: &fx.rootThreadID, ToolName: "shell",
					Status: core.ToolCallStatusExecuting, RequestedAt: now, StartedAt: &now, CreatedAt: now, UpdatedAt: now}
				if machine != "" {
					call.DaemonID = &machine
				}
				require.NoError(t, store.UpsertToolCall(ctx, repo.ORM(), call))
				return id
			}
			onCI, unnamed := running("ci-box"), running("")
			away := []string{running("laptop"), running("laptop"), running("laptop")}
			canceler := &machineCanceler{away: "laptop"}
			svc := New(Deps{
				Repo:         rowreads.WithRepo(repo),
				Chats:        chataccess.NewFromORM(repo.ORM()),
				Messages:     store.NewMessageExtStore(repo.ORM()),
				Senders:      store.NewThreadExtStore(repo.ORM()),
				Signaler:     &recordingThreadInterruptSignaler{},
				ToolCanceler: canceler,
			})

			result, err := stop(svc, fx)
			require.NoError(t, err)

			assert.ElementsMatch(t, []string{"ci-box", "", "laptop"}, canceler.asked)
			for _, reason := range canceler.reasons {
				assert.Equal(t, reasons[name], reason)
			}
			assert.Equal(t, 2, result.CancelledToolCalls)
			assert.ElementsMatch(t, away, result.UndeliverableToolCalls)

			texts := func(id string) (row, result string) {
				call, err := rowreads.Of(repo).GetToolCall(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, core.ToolCallStatusCancelled, call.Status)
				require.NotNil(t, call.ErrorMessage)
				res, err := store.FindToolCallResult(ctx, repo.ORM(), id)
				require.NoError(t, err)
				require.NotNil(t, res)
				return *call.ErrorMessage, res.Content
			}
			for _, id := range away {
				row, result := texts(id)
				assert.Equal(t, callmachine.NotConnectedMessage, row)
				assert.Equal(t, UndeliveredStopResultContent, result)
			}
			for _, id := range []string{onCI, unnamed} {
				row, result := texts(id)
				assert.Equal(t, reasons[name], row)
				assert.Equal(t, CancelledToolResultContent, result)
			}
		})
	}
}
