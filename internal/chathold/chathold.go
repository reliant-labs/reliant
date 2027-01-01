// Copyright (c) 2027 Reliant Labs

// Package chathold refuses what a held chat does not do. A chat can be held for
// a reason (chat_holds, one row per reason), and then none of its runs starts
// or goes on. A reason that ends keeps its row, so nothing starts by itself at
// that moment: the chat's owner continues the chat, which removes the rows.
//
// The refusal is decided where a run is started or sent a signal that wakes
// it: workflow.PauseService, launch.Launcher and the chat service's
// startChatRun. Callers that write something first ask before they write.
//
// "Held" and "cannot tell" are two answers. Both refuse, and the second never
// says that the chat is held: it is Unavailable, and a later attempt may go
// through.
package chathold

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
)

// ChatReader reads what a chat is held for. store.WorkflowExtStore satisfies
// it.
type ChatReader interface {
	ListChatHolds(ctx context.Context, chatID string) ([]core.ChatHold, error)
}

// RunReader reads what the chat a run belongs to is held for.
// store.WorkflowExtStore satisfies it.
type RunReader interface {
	ListRunHolds(ctx context.Context, workflowID string) ([]core.ChatHold, error)
}

// unreadable is what a person reads when it could not be told.
const unreadable = "Could not check whether this chat can go on right now. Try again in a moment."

// Error refuses something in a chat that is held, or may be.
type Error struct {
	// Holds is what the chat is held for; empty when that could not be read.
	Holds []core.ChatHold
	// Err is why it could not be read, nil when the chat is held.
	Err error
	// copying is what CheckCopy was asked about, empty for the other checks.
	copying string
}

func (e *Error) Error() string {
	if e.Err != nil {
		return "could not check whether the chat is on hold: " + e.Err.Error()
	}
	return e.message()
}

// Unwrap is what the client reads: FailedPrecondition with reason chat_held
// for a held chat, Unavailable when it could not be told.
func (e *Error) Unwrap() error {
	if e.Err != nil {
		return svcerr.WithCause(svcerr.WithMessage(svcerr.ErrUnavailable, unreadable), e.Err)
	}
	return svcerr.WithReason(svcerr.WithMessage(svcerr.ErrFailedPrecondition, e.message()), errreason.ChatHeld)
}

// Refused reports whether err is a refusal of this package, of either kind. A
// caller that answers a failed resume with a fresh start must not do so for it.
func Refused(err error) bool {
	var refusal *Error
	return errors.As(err, &refusal)
}

// Held reports whether err refuses a chat known to be held.
func Held(err error) bool {
	var refusal *Error
	return errors.As(err, &refusal) && refusal.Err == nil
}

// Check refuses while chatID is held.
func Check(ctx context.Context, reader ChatReader, chatID string) error {
	return refusal(reader.ListChatHolds(ctx, chatID))
}

// CheckRun refuses while the chat of the run workflowID is held.
func CheckRun(ctx context.Context, reader RunReader, workflowID string) error {
	return refusal(reader.ListRunHolds(ctx, workflowID))
}

// What CheckCopy is asked about, as its refusal says it.
const (
	Branched           = "branched"
	ContinuedElsewhere = "continued in another project"
)

// CheckCopy refuses to start a new chat from chatID's conversation while it is
// held, whatever for. The refusal says what cannot be done (Branched,
// ContinuedElsewhere) and not the reason.
func CheckCopy(ctx context.Context, reader ChatReader, chatID, what string) error {
	err := Check(ctx, reader, chatID)
	var refusal *Error
	if errors.As(err, &refusal) {
		refusal.copying = what
	}
	return err
}

// Ended reports whether err refuses a chat whose reasons have all ended, which
// its owner can continue.
func Ended(err error) bool {
	var refusal *Error
	return errors.As(err, &refusal) && refusal.Err == nil && len(lasting(refusal.Holds)) == 0
}

func refusal(holds []core.ChatHold, err error) error {
	if err != nil {
		return &Error{Err: err}
	}
	if len(holds) > 0 {
		return &Error{Holds: holds}
	}
	return nil
}

// lasting is the holds whose reason still applies.
func lasting(holds []core.ChatHold) []core.ChatHold {
	var out []core.ChatHold
	for _, h := range holds {
		if !h.Ended {
			out = append(out, h)
		}
	}
	return out
}

// message says what the chat is held for and who can continue it.
func (e *Error) message() string {
	still := lasting(e.Holds)
	switch {
	case e.copying != "" && len(still) > 0:
		return fmt.Sprintf("This chat is on hold and can't be %s.", e.copying)
	case e.copying != "":
		return fmt.Sprintf("This chat was on hold and can't be %s until its owner sends a message or resumes it.", e.copying)
	case len(still) > 0:
		return fmt.Sprintf("This chat is on hold%s. Once that has ended, the chat's owner can continue it with a message.", describe(still))
	}
	return "This chat was on hold and stays paused until its owner sends a message or resumes it."
}

// describe names the reasons in words. One this release has no words for is not
// named: the name in its row was not written for a person to read.
func describe(holds []core.ChatHold) string {
	var words []string
	unnamed := false
	for _, h := range holds {
		switch h.Reason {
		case core.ChatHoldProjectDeleted:
			words = append(words, "its project is scheduled for deletion")
		case core.ChatHoldOrgSuspended:
			words = append(words, "its organization is suspended")
		default:
			unnamed = true
		}
	}
	if len(words) == 0 {
		return ""
	}
	if unnamed {
		words = append(words, "there is another reason")
	}
	return ": " + strings.Join(words, ", and ")
}
