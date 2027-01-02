// Copyright (c) 2027 Reliant Labs
package handlers

import "time"

// cardCloseError is a card whose wait is over and that could not be closed, or
// whose saved decision could not be handed back. It is retried whatever its text
// says: a run that stopped trying would go on as if nobody had decided.
type cardCloseError struct{ error }

func (e *cardCloseError) Unwrap() error                     { return e.error }
func (e *cardCloseError) RetryAfter() (time.Duration, bool) { return 0, true }
func (e *cardCloseError) TemporalErrorType() string         { return "CardNotClosed" }
