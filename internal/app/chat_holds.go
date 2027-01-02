// Copyright (c) 2027 Reliant Labs

package app

import (
	"context"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/holdsweep"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
)

// ChatHolds puts chats on hold and pauses what they run (internal/holdsweep).
// Every worker runs it; one at a time passes.
type ChatHolds struct{ sweeper *holdsweep.Sweeper }

// ChatHoldsDeps is the holds' switch and store, and what stops a chat's run,
// its commands and its compaction.
type ChatHoldsDeps struct {
	Reconciler *configv1.ReconcilerConfig
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	DB        catalogreads.DB
	Temporal  *TemporalClient
	Router    *WorkerDaemonRouter
	Pause     *v2workflow.PauseService
	Runs      *runs.Service
	Locks     dblock.Service
}

// NewChatHolds builds the loop.
//
//forge:root-only worker
func NewChatHolds(d ChatHoldsDeps) (*ChatHolds, error) {
	mode, err := holdsweep.ParseMode(d.Reconciler.GetChatHolds())
	if err != nil {
		return nil, err
	}
	sweeper, err := holdsweep.New(holdsweep.Deps{
		Mode:      mode,
		Store:     store.NewChatHoldExtStore(d.DB),
		Chats:     store.NewChatExtStore(d.DB),
		Runs:      d.Pause,
		ChatLocks: d.Runs,
		ToolCalls: threads.New(threads.Deps{
			Repo: rowreads.Publishing(d.DB, d.Publisher), Chats: chataccess.NewFromORM(d.DB),
			Messages: store.NewMessageExtStore(d.DB), Senders: store.NewThreadExtStore(d.DB),
			Signaler: d.Temporal.Client, ToolCanceler: d.Router.NATSDaemonRouter,
		}),
		Compactions: d.Runs,
		Locks:       d.Locks,
		Overdue:     func(chats int) { observability.ChatHoldsOverdue.Set(float64(chats)) },
	})
	if err != nil {
		return nil, err
	}
	return &ChatHolds{sweeper: sweeper}, nil
}

// Run passes until ctx ends.
func (h *ChatHolds) Run(ctx context.Context) error { return h.sweeper.Run(ctx) }
