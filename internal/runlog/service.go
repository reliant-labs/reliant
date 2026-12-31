// Copyright (c) 2025 Reliant Labs

// Package runlog reads a run's event log (run_event_log): the per-run,
// seq-ordered projection of the chat update ledger that Reliant Engine's
// StreamRunEvents (slice 1) will serve. A reader resumes with after_seq, the
// last seq it saw. The log is written by store.ProjectRunEvent;
// dev-docs/design/run-event-log.md has the design.
package runlog

import (
	"context"
	"errors"
	"log/slog"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// DefaultLimit is the page size of a read that names none; MaxLimit is the
// largest a read may ask for.
const (
	DefaultLimit = 100
	MaxLimit     = 1000
)

// Deps holds dependencies for the runlog package.
//
// Events, Runs and Chats are required, but New refuses a nil one with an
// error, so a construction that leaves one out fails there, never with a nil
// dereference later: hence forge:optional-dep, which lets the generated test
// factory build the package with none.
type Deps struct {
	// forge:optional-dep
	Logger *slog.Logger
	// forge:optional-dep
	Config *config.Config
	// forge:optional-dep
	Events Events
	// forge:optional-dep
	Runs Runs
	// forge:optional-dep
	Chats Chats
}

//forge:contract
type service struct {
	deps Deps
}

// New creates a runlog service over deps.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Events == nil || deps.Runs == nil || deps.Chats == nil {
		return nil, errors.New("runlog: Deps.Events, Deps.Runs and Deps.Chats are required")
	}
	return &service{deps: deps}, nil
}

// NewFromORM builds the service over db's run log, workflows and chats.
func NewFromORM(db orm.Context) (Service, error) {
	return NewInstrumented(Deps{
		Events: store.NewRunEventLogExtStore(db),
		Runs:   store.NewWorkflowExtStore(db),
		Chats:  store.NewChatExtStore(db),
	})
}

// Events returns the events of the root run runID with seq > afterSeq, in seq
// order: at most limit of them, DefaultLimit when limit <= 0, never more than
// MaxLimit. The caller must own the run's chat; a run that is missing, not a
// root run, or not the caller's is NotFound, so its existence is not
// disclosed. An empty result means the reader is caught up.
func (s *service) Events(ctx context.Context, userID, runID string, afterSeq int64, limit int) ([]core.RunLogEvent, error) {
	if s.deps.Events == nil || s.deps.Runs == nil || s.deps.Chats == nil {
		return nil, svcerr.Internal("run event log is not configured")
	}
	if runID == "" {
		return nil, svcerr.InvalidArgument("run_id is required")
	}
	if afterSeq < 0 {
		return nil, svcerr.InvalidArgument("after_seq must not be negative")
	}
	switch {
	case limit <= 0:
		limit = DefaultLimit
	case limit > MaxLimit:
		limit = MaxLimit
	}

	run, err := s.deps.Runs.LoadWorkflow(ctx, runID)
	if err != nil {
		if svcerr.IsNotFound(err) {
			return nil, svcerr.NotFound("run")
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read run"))
	}
	// The log is the root run's: a child workflow has none of its own.
	if run == nil || (run.ParentID != nil && *run.ParentID != "") {
		return nil, svcerr.NotFound("run")
	}
	chat, err := s.deps.Chats.GetChatRow(ctx, run.ChatID)
	if err != nil {
		if errors.Is(err, core.ErrChatNotFound) {
			return nil, svcerr.NotFound("run")
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read run"))
	}
	if !authz.CanOwnChat(ctx, userID, chat) {
		return nil, svcerr.NotFound("run")
	}

	events, err := s.deps.Events.ListRunLogEvents(ctx, run.ID, afterSeq, limit)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read run events"))
	}
	return events, nil
}
