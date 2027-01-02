// Copyright (c) 2027 Reliant Labs
package handlers

import (
	"context"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/logging"
)

// cardCloseWarnAttempt is the failed attempt from which a card that cannot be
// closed is reported: closing it has no last attempt, so nothing else would say
// that its run is stuck.
const cardCloseWarnAttempt = 10

// cardCloseError is a card whose wait is over and that could not be closed, or
// whose saved decision could not be handed back. It is retried whatever its text
// says: a run that stopped trying would go on as if nobody had decided.
type cardCloseError struct{ error }

func (e *cardCloseError) Unwrap() error                     { return e.error }
func (e *cardCloseError) RetryAfter() (time.Duration, bool) { return 0, true }
func (e *cardCloseError) TemporalErrorType() string         { return "CardNotClosed" }

// cardNotClosed is err as the failure of closing the card cardID.
func cardNotClosed(ctx context.Context, cardID string, err error) error {
	if attempt := activity.GetInfo(ctx).Attempt; attempt >= cardCloseWarnAttempt {
		logging.WarnContext(ctx, "A card whose wait is over still cannot be closed; its run waits for it",
			"cardID", cardID, "attempt", attempt, "error", err)
	}
	return &cardCloseError{err}
}
