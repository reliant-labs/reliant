// Copyright (c) 2027 Reliant Labs

// Package holdsweep puts chats on hold and sees to it that what they run stops
// (chat_holds, internal/chathold): a pass a minute, on one worker.
//
// A hold never costs anybody work: a run is paused, never ended. What a run does
// when its hold is over is its owner's to say, so a hold whose reasons have
// ended stays over a paused run.
//
//forge:exclude-contract: one concrete loop over the roles it declares; no second implementation and no seam to fake
package holdsweep

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow"
)

const (
	// passInterval is how long a chat's run may go on after the reason to hold
	// it came up.
	passInterval = time.Minute
	// chatTimeout bounds what is done to one chat. It is well below the minute
	// after which a pause that was about to be sent counts as settled
	// (core.HeldLiveChat.SendSettled).
	chatTimeout = 30 * time.Second
	// concurrency is how many chats a pass sees to at once. A pass tries every
	// chat, so those that fail never keep it from the others.
	concurrency = 8
)

// Mode is reconciler.chat_holds.
type Mode string

// The three modes. Nothing else is accepted.
const (
	Off   Mode = "off"
	Count Mode = "count"
	On    Mode = "on"
)

// ParseMode reads a configured mode. Empty is off; anything other than the
// three modes is an error, never a guess.
func ParseMode(s string) (Mode, error) {
	switch m := Mode(s); m {
	case "":
		return Off, nil
	case Off, Count, On:
		return m, nil
	}
	return Off, fmt.Errorf("reconciler.chat_holds %q: want off, count or on", s)
}

// Store is the holds and what they hold. store.ChatHoldExtStore satisfies it.
type Store interface {
	HoldChatOfDeletedProject(ctx context.Context, chatID string) (held bool, err error)
	EndHoldsOfLiveProjects(ctx context.Context) error
	MarkHoldPauseSent(ctx context.Context, chatID string) (bool, error)
	ListProjectChatsToHold(ctx context.Context) ([]string, error)
	CountProjectChatsToHold(ctx context.Context) (core.HoldCount, error)
}

// Runs stops a run and says what it was last asked. *workflow.PauseService
// satisfies it.
type Runs interface {
	PauseWorkflow(ctx context.Context, workflowID, chatID, reason string) error
	PauseStanding(ctx context.Context, workflowID string) (workflow.PauseStanding, error)
	SettleEndedHold(ctx context.Context, held core.HeldLiveChat, standing workflow.PauseStanding) (goesOn bool, err error)
}

// Chats reads the held chats that still run, and removes the holds of one once
// every reason has ended. store.ChatExtStore satisfies it.
type Chats interface {
	ListHeldLiveChats(ctx context.Context, chatID string) ([]core.HeldLiveChat, error)
	ReleaseEndedChatHolds(ctx context.Context, chatID string) error
}

// ChatLocks is the chats' run-control lock, which whoever saves a decision
// holds too. *runs.Service satisfies it.
type ChatLocks interface {
	TryLockRunControl(ctx context.Context, chatID string) (release func(), err error)
}

// ToolCalls stops what a chat runs on a machine. *threads.Service satisfies it.
type ToolCalls interface {
	CancelChatToolCalls(ctx context.Context, opts threads.CancelChatToolCallsOpts) (threads.CancelChatToolCallsResult, error)
}

// Compactions stops a chat's compaction, which the pause of its run does not
// reach. *runs.Service satisfies it.
type Compactions interface {
	CancelCompaction(ctx context.Context, chatID string) error
}

// Locks elects the one worker that runs a pass. dblock.Service satisfies it.
type Locks interface {
	TryLock(ctx context.Context, key dblock.Key) (release func(), ok bool, err error)
}

// Deps is what the sweeper reads and stops.
type Deps struct {
	// Mode is whether chats are held; "" is off.
	Mode        Mode
	Store       Store
	Chats       Chats
	Runs        Runs
	ChatLocks   ChatLocks
	ToolCalls   ToolCalls
	Compactions Compactions
	Locks       Locks
	// Overdue is told after each pass how many held chats still run ten minutes
	// after they should not.
	Overdue func(chats int)
}

// Sweeper holds chats.
type Sweeper struct{ deps Deps }

// New returns the sweeper over deps, all of which are required.
func New(deps Deps) (*Sweeper, error) {
	if _, err := ParseMode(string(deps.Mode)); err != nil {
		return nil, err
	}
	if deps.Store == nil || deps.Chats == nil || deps.Runs == nil || deps.ChatLocks == nil || deps.ToolCalls == nil ||
		deps.Compactions == nil || deps.Locks == nil || deps.Overdue == nil {
		return nil, errors.New("holdsweep: all dependencies are required")
	}
	return &Sweeper{deps: deps}, nil
}

// Run passes once a minute until ctx ends. A pass that fails is logged and made
// up for by the next.
func (s *Sweeper) Run(ctx context.Context) error {
	t := time.NewTicker(passInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := s.Pass(ctx); err != nil && ctx.Err() == nil {
				logging.WarnContext(ctx, "chat holds: pass failed; the next one makes up for it", "error", err)
			}
		}
	}
}

// Pass holds the chats there is a reason to hold, and sees to every held chat
// that still runs, unless another worker is doing so. A chat that fails does
// not hold up the others. While holds are off it does nothing, and while they
// are only counted it reads and logs.
func (s *Sweeper) Pass(ctx context.Context) error {
	if s.deps.Mode != Count && s.deps.Mode != On {
		return nil
	}
	release, ok, err := s.deps.Locks.TryLock(ctx, dblock.ChatHolds)
	if err != nil || !ok {
		return err
	}
	defer release()
	if s.deps.Mode == Count {
		start := time.Now()
		n, err := s.deps.Store.CountProjectChatsToHold(ctx)
		if err != nil {
			return err
		}
		took := time.Since(start)
		held, heldTook, err := s.heldLive(ctx)
		if err != nil {
			return err
		}
		logging.InfoContext(ctx, "chat holds: counted only, nothing was held", "reason", core.ChatHoldProjectDeleted,
			"chats", n.Chats, "live", n.Live, "paused", n.Paused, "queued", n.Queued, "onPool", n.OnPool,
			"took", took, "held", len(held), "heldTook", heldTook)
		return nil
	}

	if err := s.deps.Store.EndHoldsOfLiveProjects(ctx); err != nil {
		return err
	}
	held, heldTook, err := s.heldLive(ctx)
	if err != nil {
		return err
	}
	overdue := 0
	for _, chat := range held {
		if chat.Overdue {
			overdue++
			logging.ErrorContext(ctx, "A chat on hold still runs ten minutes after it should have stopped",
				"chatID", chat.ChatID, "workflowID", chat.WorkflowID, "reasonApplies", chat.Lasting)
		}
	}
	s.deps.Overdue(overdue)
	failed := each(ctx, held, func(c core.HeldLiveChat) string { return c.ChatID }, s.seeTo)

	start := time.Now()
	toHold, err := s.deps.Store.ListProjectChatsToHold(ctx)
	if err != nil {
		return errors.Join(failed, err)
	}
	logging.InfoContext(ctx, "chat holds: pass", "held", len(held), "heldTook", heldTook, "toHold", len(toHold), "toHoldTook", time.Since(start))
	return errors.Join(failed, each(ctx, toHold, func(id string) string { return id }, s.hold))
}

// heldLive lists every held chat that still runs, and how long that took. With
// many holds the database reads all chats for it.
func (s *Sweeper) heldLive(ctx context.Context) ([]core.HeldLiveChat, time.Duration, error) {
	start := time.Now()
	held, err := s.deps.Chats.ListHeldLiveChats(ctx, "")
	return held, time.Since(start), err
}

// each does one thing with every chat, several at once, and returns how many
// failed and how the first of them did.
func each[T any](ctx context.Context, chats []T, id func(T) string, do func(ctx context.Context, chat T) error) error {
	var (
		g      errgroup.Group
		mu     sync.Mutex
		failed int
		first  error
	)
	g.SetLimit(concurrency)
	for _, chat := range chats {
		if ctx.Err() != nil {
			break
		}
		g.Go(func() error {
			if err := do(ctx, chat); err != nil {
				mu.Lock()
				defer mu.Unlock()
				if failed++; first == nil {
					first = fmt.Errorf("chat %s: %w", id(chat), err)
				}
			}
			return nil
		})
	}
	_ = g.Wait()
	if failed > 0 {
		return fmt.Errorf("%d of %d chats failed, one of them %w", failed, len(chats), first)
	}
	return ctx.Err()
}

// hold holds chatID if its project is still scheduled for deletion, and stops
// what it runs.
func (s *Sweeper) hold(ctx context.Context, chatID string) error {
	return s.locked(ctx, chatID, func(ctx context.Context) error {
		held, err := s.deps.Store.HoldChatOfDeletedProject(ctx, chatID)
		if err != nil || !held {
			return err
		}
		return s.stop(ctx, chatID)
	})
}

// seeTo stops a held chat that still runs, or settles it when every reason for
// its hold has ended.
func (s *Sweeper) seeTo(ctx context.Context, chat core.HeldLiveChat) error {
	if chat.Lasting {
		return s.locked(ctx, chat.ChatID, func(ctx context.Context) error { return s.stop(ctx, chat.ChatID) })
	}
	if !chat.RootLive {
		return nil
	}
	// Read before the chat is locked, for a read takes up to seconds and the
	// chat's owner may be waiting.
	standing, err := s.deps.Runs.PauseStanding(ctx, chat.WorkflowID)
	if err != nil {
		return err
	}
	return s.locked(ctx, chat.ChatID, func(ctx context.Context) error {
		now, err := s.live(ctx, chat.ChatID)
		if err != nil || now == nil || !now.Same(chat) {
			return err // the next pass looks again
		}
		goesOn, err := s.deps.Runs.SettleEndedHold(ctx, *now, standing)
		if err != nil || !goesOn {
			return err
		}
		return s.deps.Chats.ReleaseEndedChatHolds(ctx, chat.ChatID)
	})
}

// stop stops what chatID runs. The caller has the chat's lock. The commands go
// first: a run that is paused no longer waits for them, and nothing would stop
// them after it. When they cannot be read, the run is not paused either.
func (s *Sweeper) stop(ctx context.Context, chatID string) error {
	chat, err := s.live(ctx, chatID)
	if err != nil || chat == nil || !chat.Lasting {
		return err
	}
	if err := s.deps.Compactions.CancelCompaction(ctx, chatID); err != nil {
		return fmt.Errorf("stop its compaction: %w", err)
	}
	if _, err := s.deps.ToolCalls.CancelChatToolCalls(ctx, threads.CancelChatToolCallsOpts{UserID: chat.UserID, ChatID: chatID, Held: true}); err != nil {
		return fmt.Errorf("stop its tool calls: %w", err)
	}
	if !chat.RootLive {
		return nil
	}
	lasting, err := s.deps.Store.MarkHoldPauseSent(ctx, chatID)
	if err != nil || !lasting {
		return err // the reason ended meanwhile
	}
	return s.deps.Runs.PauseWorkflow(ctx, chat.WorkflowID, chatID, "hold")
}

// live is chatID if it is held and still runs, else nil.
func (s *Sweeper) live(ctx context.Context, chatID string) (*core.HeldLiveChat, error) {
	chats, err := s.deps.Chats.ListHeldLiveChats(ctx, chatID)
	if err != nil || len(chats) == 0 {
		return nil, err
	}
	return &chats[0], nil
}

// locked runs do under chatID's run-control lock, within chatTimeout. Without
// the lock nothing is done.
func (s *Sweeper) locked(ctx context.Context, chatID string, do func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, chatTimeout)
	defer cancel()
	release, err := s.deps.ChatLocks.TryLockRunControl(ctx, chatID)
	if err != nil {
		return err
	}
	defer release()
	return do(ctx)
}
