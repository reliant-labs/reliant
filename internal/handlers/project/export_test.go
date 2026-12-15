package project

import (
	"context"
	"testing"
	"time"
)

// SetCheckoutWarningBudget shrinks how long an attach waits for the folder's
// git remote, for one test. Not parallel-safe: package state.
func SetCheckoutWarningBudget(t *testing.T, d time.Duration) {
	t.Helper()
	prev := checkoutWarningBudget
	checkoutWarningBudget = d
	t.Cleanup(func() { checkoutWarningBudget = prev })
}

// WaitForCheckoutFacts blocks until everything s's attaches learn from their
// checkouts after their response has finished.
func (s *Service) WaitForCheckoutFacts() { s.checkoutFacts.Wait() }

// WaitForPurges blocks until every immediate purge s started after its
// request returned has finished.
func (s *Service) WaitForPurges() { s.purges.Wait() }

// SetScheduleRetry makes s retry a trigger schedule sync that failed after
// wait (doubling up to maxWait), attempts times in all. Per service, so
// parallel-safe.
func (s *Service) SetScheduleRetry(wait, maxWait time.Duration, attempts int) {
	s.scheduleRetries.mu.Lock()
	defer s.scheduleRetries.mu.Unlock()
	s.scheduleRetries.policy = &scheduleRetryPolicy{firstWait: wait, maxWait: maxWait, attempts: attempts, attemptBudget: time.Minute}
}

// SetScheduleRetryTimer replaces the backoff timer of s's schedule retries:
// after(d) is the channel a wait of d fires on.
func (s *Service) SetScheduleRetryTimer(after func(d time.Duration) <-chan time.Time) {
	s.scheduleRetries.mu.Lock()
	defer s.scheduleRetries.mu.Unlock()
	s.scheduleRetries.after = after
}

// WaitForScheduleRetries blocks until every background schedule retry s
// started has converged or given up, or fails the test once ctx ends.
func (s *Service) WaitForScheduleRetries(t *testing.T, ctx context.Context) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		s.scheduleRetries.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("the background schedule retries did not finish: %v", context.Cause(ctx))
	}
}

// SetMoveWait shrinks how long MoveProjectToOrg waits for a move's saga, and
// how often it looks, for one test. Not parallel-safe: package state.
func SetMoveWait(t *testing.T, wait, poll time.Duration) {
	t.Helper()
	prevWait, prevPoll := moveWait, movePoll
	moveWait, movePoll = wait, poll
	t.Cleanup(func() { moveWait, movePoll = prevWait, prevPoll })
}

// SetListProjectDaemonsPage shrinks how many projects ListProjectDaemons reads
// at a time, for one test. Not parallel-safe: package state.
func SetListProjectDaemonsPage(t *testing.T, n int) {
	t.Helper()
	prev := listProjectDaemonsPage
	listProjectDaemonsPage = n
	t.Cleanup(func() { listProjectDaemonsPage = prev })
}
