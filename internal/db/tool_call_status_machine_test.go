// Copyright (c) 2025 Reliant Labs
package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// raceStore runs between once, after a status write has read the row and
// before it writes.
type raceStore struct {
	db.ToolCallStatusStore
	between func()
}

func (s *raceStore) GetToolCall(ctx context.Context, id string) (*core.ToolCall, error) {
	call, err := s.ToolCallStatusStore.GetToolCall(ctx, id)
	if between := s.between; between != nil {
		s.between = nil
		between()
	}
	return call, err
}

// "Move to background" and the machine's answer to it are written by two
// processes at about the same time. Whichever is written last, the row ends with
// the answer's process and machine: the write that knows neither must not put
// back what it read before the answer landed, or nothing could reach the running
// process any more.
func TestUpsertToolCallStatus_KeepsTheMachinesAnswerBesideAMoveToBackground(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	chosen, answered, process := "daemon-chosen", "daemon-that-answered", "proc-1"

	for _, answerFirst := range []bool{true, false} {
		name := "the move is written first"
		if answerFirst {
			name = "the answer is written first"
		}
		t.Run(name, func(t *testing.T) {
			seeded := dbtest.SeedToolCall(t, ctx, repo, `{"command":"npm run dev"}`)
			now := time.Now().UTC()
			write := func(s db.ToolCallStatusStore, status core.ToolCallStatus, processID, daemonID *string) {
				t.Helper()
				require.NoError(t, db.UpsertToolCallStatus(ctx, s, &core.ToolCall{
					ID: seeded.ToolCallID, ChatID: seeded.ChatID, ToolName: "shell", Status: status,
					BackgroundProcessID: processID, DaemonID: daemonID, RequestedAt: now, CreatedAt: now, UpdatedAt: now,
				}))
			}
			answer := func(s db.ToolCallStatusStore) {
				write(s, core.ToolCallStatusBackgrounded, &process, &answered)
			}
			move := func(s db.ToolCallStatusStore) { write(s, core.ToolCallStatusBackgrounded, nil, nil) }
			write(rows, core.ToolCallStatusExecuting, nil, &chosen)

			// Both have read the row before either writes.
			last, first := answer, move
			if answerFirst {
				last, first = move, answer
			}
			last(&raceStore{ToolCallStatusStore: rows, between: func() { first(rows) }})

			call, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			require.NotNil(t, call.BackgroundProcessID, "the process id the machine reported is lost")
			assert.Equal(t, process, *call.BackgroundProcessID)
			require.NotNil(t, call.DaemonID)
			assert.Equal(t, answered, *call.DaemonID, "the machine that answered")
		})
	}
}

// The process id and the machine are one address. A write that names another
// machine and no process drops the old process id, which is not one of that
// machine's; one that names the same machine keeps it.
func TestUpsertToolCallStatus_TheProcessIDNeverOutlivesItsMachine(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	str := func(s string) *string { return &s }
	for _, tc := range []struct {
		name                       string
		haveProcess, haveMachine   *string
		writeProcess, writeMachine *string
		wantProcess, wantMachine   *string
	}{
		{"neither is named", str("p-1"), str("m-1"), nil, nil, str("p-1"), str("m-1")},
		{"the same machine", str("p-1"), str("m-1"), nil, str("m-1"), str("p-1"), str("m-1")},
		{"another machine", str("p-1"), str("m-1"), nil, str("m-2"), nil, str("m-2")},
		{"another machine and its process", str("p-1"), str("m-1"), str("p-2"), str("m-2"), str("p-2"), str("m-2")},
		{"the machine was not recorded", str("p-1"), nil, nil, str("m-1"), str("p-1"), str("m-1")},
		{"the process comes later", nil, str("m-1"), str("p-1"), nil, str("p-1"), str("m-1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seeded := dbtest.SeedToolCall(t, ctx, repo, `{"command":"npm run dev"}`)
			now := time.Now().UTC()
			for _, w := range [][2]*string{{tc.haveProcess, tc.haveMachine}, {tc.writeProcess, tc.writeMachine}} {
				require.NoError(t, db.UpsertToolCallStatus(ctx, rows, &core.ToolCall{
					ID: seeded.ToolCallID, ChatID: seeded.ChatID, ToolName: "shell", Status: core.ToolCallStatusBackgrounded,
					BackgroundProcessID: w[0], DaemonID: w[1], RequestedAt: now, CreatedAt: now, UpdatedAt: now,
				}))
			}
			call, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			assert.Equal(t, tc.wantProcess, call.BackgroundProcessID, "process")
			assert.Equal(t, tc.wantMachine, call.DaemonID, "machine")
		})
	}
}

// The reconciler closes a background command's call with what the command used.
// A write that read the row before that, and knows no figures, keeps them.
func TestUpsertToolCallStatus_KeepsTheUsageAStaleWriteDidNotRead(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	for name, stale := range map[string]core.ToolCallStatus{
		"a stop":                   core.ToolCallStatusCancelled,
		"a move to the background": core.ToolCallStatusBackgrounded,
		"an end without figures":   core.ToolCallStatusCompleted,
	} {
		t.Run(name, func(t *testing.T) {
			seeded := dbtest.SeedToolCall(t, ctx, repo, `{"command":"npm run dev"}`)
			now := time.Now().UTC()
			write := func(s db.ToolCallStatusStore, status core.ToolCallStatus, cpu, peak, written *int64) {
				t.Helper()
				call := &core.ToolCall{
					ID: seeded.ToolCallID, ChatID: seeded.ChatID, ToolName: "shell", Status: status,
					CPUMs: cpu, PeakMemoryBytes: peak, WrittenBytes: written, RequestedAt: now, CreatedAt: now, UpdatedAt: now,
				}
				if status.IsTerminal() {
					call.CompletedAt = &now
				}
				require.NoError(t, db.UpsertToolCallStatus(ctx, s, call))
			}
			write(rows, core.ToolCallStatusBackgrounded, nil, nil, nil)
			write(&raceStore{ToolCallStatusStore: rows, between: func() {
				write(rows, core.ToolCallStatusCompleted, ptr.Of(int64(1500)), ptr.Of(int64(2048)), ptr.Of(int64(0)))
			}}, stale, nil, nil, nil)

			call, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			assert.Equal(t, ptr.Of(int64(1500)), call.CPUMs, "cpu")
			assert.Equal(t, ptr.Of(int64(2048)), call.PeakMemoryBytes, "peak memory")
			assert.Equal(t, ptr.Of(int64(0)), call.WrittenBytes, "written")
		})
	}
}
