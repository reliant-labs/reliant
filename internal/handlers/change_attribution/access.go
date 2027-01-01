package change_attribution

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// storedAccessTrust is how old a stored grant may be here. It is half of
	// core.IntegrationAccessFreshness so that, with the ten minutes an open
	// page keeps an answer, lost access stops showing within the hour.
	storedAccessTrust = core.IntegrationAccessFreshness / 2
	// liveAccessTTL is how long a live answer is reused, and so how often one
	// person's page loads ask GitHub.
	liveAccessTTL = 10 * time.Minute
	// liveFailureTTL is how long a failed check stands before the next try.
	liveFailureTTL = time.Minute
	// liveCheckTimeout bounds one check. It is not the caller's deadline: the
	// callers waiting on one check share it.
	liveCheckTimeout = 20 * time.Second
	// maxLivePeople bounds the answers kept in memory.
	maxLivePeople = 2000
)

// repositoryAccess is the provider ids of the repositories named repo that
// userID's own GitHub account can access, or why other members' chats are not
// shown. No ids is always a reason, so every doubt shows nothing.
//
// A stored grant (integration_event_access) answers when there is a recent
// one. Those are kept only for people with a GitHub trigger, so for everyone
// else GitHub is asked as the person. That answer is kept in memory and never
// written to the table: a grant there also routes events to the person's
// triggers, and lets them enrol the repository in the pipeline, and opening a
// page must do neither.
func (s *Service) repositoryAccess(ctx context.Context, userID, repo string) ([]string, pb.TeamContributions) {
	grants, err := s.deps.Grants.FreshIntegrationAccessByLabel(ctx, userID, core.ChatPRLinkGitHub, repo, s.now().Add(-storedAccessTrust))
	if err != nil {
		logging.WarnContext(ctx, "change attribution: could not read stored repository access", "user_id", userID, "error", err)
	}
	if err == nil && len(grants) > 0 {
		var ids []string
		for _, g := range grants {
			ids = append(ids, g.ResourceKey)
		}
		return ids, pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED
	}
	repos, err := s.live.repositories(ctx, userID)
	switch {
	case ghaccess.IsPermanent(err):
		return nil, pb.TeamContributions_TEAM_CONTRIBUTIONS_GITHUB_NOT_CONNECTED
	case err != nil:
		return nil, pb.TeamContributions_TEAM_CONTRIBUTIONS_CHECK_FAILED
	case len(repos[strings.ToLower(repo)]) == 0:
		return nil, pb.TeamContributions_TEAM_CONTRIBUTIONS_NO_REPOSITORY_ACCESS
	}
	return repos[strings.ToLower(repo)], pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED
}

// teamAccess is repositoryAccess for a caller who asked for orgID's chats. A
// credential an agent can hold is never shown another person's chats, as for a
// shared chat (authz's viewer rule).
func (s *Service) teamAccess(ctx context.Context, userID, orgID, repo string) ([]string, pb.TeamContributions) {
	if orgID == "" || auth.RequirePerson(ctx, "see what the organization made with Reliant") != nil {
		return nil, pb.TeamContributions_TEAM_CONTRIBUTIONS_NOT_REQUESTED
	}
	return s.repositoryAccess(ctx, userID, repo)
}

var errNoGitHub = errors.New("change attribution: this deployment cannot read GitHub as the caller")

// liveAccess answers which repositories a person's own GitHub account can
// access, asking GitHub at most once per person at a time and per TTL.
type liveAccess struct {
	github GitHub
	now    func() time.Time
	flight singleflight.Group

	mu     sync.Mutex
	people map[string]liveAnswer
}

type liveAnswer struct {
	// repos is repository ids by lowercased owner/name.
	repos map[string][]string
	err   error
	until time.Time
}

func newLiveAccess(github GitHub, now func() time.Time) *liveAccess {
	return &liveAccess{github: github, now: now, people: map[string]liveAnswer{}}
}

func (l *liveAccess) repositories(ctx context.Context, userID string) (map[string][]string, error) {
	if l.github == nil {
		return nil, errNoGitHub
	}
	if a, ok := l.cached(userID); ok {
		return a.repos, a.err
	}
	done := l.flight.DoChan(userID, func() (any, error) {
		// A caller that missed the cache just before the last check ended.
		if a, ok := l.cached(userID); ok {
			return a, nil
		}
		return l.check(context.WithoutCancel(ctx), userID), nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-done:
		a, ok := res.Val.(liveAnswer)
		if !ok {
			return nil, res.Err
		}
		return a.repos, a.err
	}
}

func (l *liveAccess) check(ctx context.Context, userID string) liveAnswer {
	ctx, cancel := context.WithTimeout(ctx, liveCheckTimeout)
	defer cancel()
	// The answer's age counts from before GitHub was asked.
	asked := l.now()
	grants, err := l.github.ReadAccess(ctx, userID)
	a := liveAnswer{err: err, until: asked.Add(liveFailureTTL)}
	if err != nil {
		logging.InfoContext(ctx, "change attribution: could not check repository access at GitHub",
			"user_id", userID, "permanent", ghaccess.IsPermanent(err), "error", err)
	} else {
		a.until = asked.Add(liveAccessTTL)
		a.repos = make(map[string][]string, len(grants))
		for _, g := range grants {
			name := strings.ToLower(g.ResourceLabel)
			if !slices.Contains(a.repos[name], g.ResourceKey) {
				a.repos[name] = append(a.repos[name], g.ResourceKey)
			}
		}
	}
	l.keep(userID, a)
	return a
}

func (l *liveAccess) cached(userID string) (liveAnswer, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.people[userID]
	return a, ok && l.now().Before(a.until)
}

func (l *liveAccess) keep(userID string, a liveAnswer) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.people) >= maxLivePeople {
		now := l.now()
		for id, old := range l.people {
			if !now.Before(old.until) {
				delete(l.people, id)
			}
		}
		for id := range l.people {
			if len(l.people) < maxLivePeople {
				break
			}
			delete(l.people, id)
		}
	}
	l.people[userID] = a
}
