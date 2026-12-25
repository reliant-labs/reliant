// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"time"
)

// Attention is how much of an org's GTM work waits on a person.
type Attention struct {
	// InReview, NeedsResponse and SendsInDoubt move only when a person
	// acts: items in REVIEW, SENT emails whose thread needs a response, and
	// emails held by a send whose outcome is unknown.
	InReview      int
	NeedsResponse int
	SendsInDoubt  int
	// ProposedStrategies and NewSignals are suggestions a person may take up.
	ProposedStrategies int
	NewSignals         int
}

// GetAttention counts the org's GTM work that waits on a person.
func (s *service) GetAttention(ctx context.Context, actor Actor) (Attention, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Attention{}, err
	}
	return s.store.CountAttention(ctx, actor.OrgID, s.inDoubtBefore())
}

// inDoubtBefore is the time a hold must have been taken by for its send to
// be over, so that only a person can settle it (holdMayBeInFlight).
func (s *service) inDoubtBefore() time.Time { return s.now().Add(-2 * s.sendTimeout) }
