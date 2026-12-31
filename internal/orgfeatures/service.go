// yours: scaffolded once, never touched again — forge will not overwrite this file
// Service implementation; canonical pattern in `forge skill load service-layer`.

// Package orgfeatures is an org's own switches for its self-serve features
// (featuregate.SelfServe: GTM today): the one reader and writer of
// org_feature_opt_ins. featuregate.NewOptIn asks it (OptedIn) on every
// gated call, so its answers are cached for CacheTTL per process; a Set in
// this process replaces its own cached answer at once, and another process
// (the worker) sees it within CacheTTL.
//
// It decides nothing about who may flip a switch: its callers check that
// (GtmService.SetGtmOrgEnabled: an owner or admin of the org, as a person).
package orgfeatures

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/store"
)

// CacheTTL bounds how long a process trusts an org's switch it read: the lag
// between an admin's change in the API server and the worker's agent tools
// seeing it. Errors are never cached.
const CacheTTL = 15 * time.Second

// ErrUnavailable answers every call of a service built with no Rows or
// Writes.
var ErrUnavailable = svcerr.Unavailable("organization features are not available on this server")

// ErrNotSelfServe refuses a switch for a feature outside
// featuregate.SelfServe.
var ErrNotSelfServe = svcerr.InvalidArgument("not a feature an organization can turn on itself")

// Deps holds dependencies for the orgfeatures package.
type Deps struct {
	// forge:optional-dep
	Logger *slog.Logger
	// forge:optional-dep
	Config *config.Config

	// Rows and Writes are org_feature_opt_ins. nil: every read and write
	// answers ErrUnavailable (a server with no database).
	// forge:optional-dep
	Rows Rows
	// forge:optional-dep
	Writes Writes
	// Now is the clock the cache reads; nil is time.Now.
	// forge:optional-dep
	Now func() time.Time
}

// OptIn is an org's switch for a feature. A switch never set is the zero
// value with its OrgID and Feature: off, no UpdatedBy, a zero UpdatedAt.
type OptIn struct {
	OrgID     string
	Feature   featuregate.Feature
	Enabled   bool
	UpdatedBy string
	UpdatedAt time.Time
}

// SetInput sets OrgID's switch for Feature to Enabled, as UserID.
type SetInput struct {
	OrgID   string
	Feature featuregate.Feature
	Enabled bool
	UserID  string
}

//forge:contract
type service struct {
	deps Deps
	now  func() time.Time

	mu      sync.Mutex
	answers map[cacheKey]cached
}

type cacheKey struct {
	feature featuregate.Feature
	orgID   string
}

type cached struct {
	on      bool
	expires time.Time
}

// New creates a new orgfeatures service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &service{deps: deps, now: now, answers: map[cacheKey]cached{}}, nil
}

func check(f featuregate.Feature, orgID string) error {
	if strings.TrimSpace(orgID) == "" {
		return svcerr.InvalidArgument("org_id is required")
	}
	if !slices.Contains(featuregate.SelfServe, f) {
		return ErrNotSelfServe
	}
	return nil
}

// Get returns orgID's switch for f, read now (never from the cache): the
// zero OptIn when it was never set.
func (s *service) Get(ctx context.Context, f featuregate.Feature, orgID string) (OptIn, error) {
	if err := check(f, orgID); err != nil {
		return OptIn{}, err
	}
	if s.deps.Rows == nil {
		return OptIn{}, ErrUnavailable
	}
	row, err := s.deps.Rows.GetOrgFeatureOptInByPK(ctx, orgID, string(f))
	switch {
	case svcerr.IsNotFound(err):
		s.remember(f, orgID, false)
		return OptIn{OrgID: orgID, Feature: f}, nil
	case err != nil:
		return OptIn{}, err
	}
	s.remember(f, orgID, row.Enabled)
	return optInOf(row), nil
}

// Set records in.Enabled as in.OrgID's switch for in.Feature, set by
// in.UserID now, and returns it as stored. This process's cached answer is
// replaced at once.
func (s *service) Set(ctx context.Context, in SetInput) (OptIn, error) {
	if err := check(in.Feature, in.OrgID); err != nil {
		return OptIn{}, err
	}
	if strings.TrimSpace(in.UserID) == "" {
		return OptIn{}, svcerr.InvalidArgument("user_id is required")
	}
	if s.deps.Writes == nil {
		return OptIn{}, ErrUnavailable
	}
	row, err := s.deps.Writes.SetOrgFeatureOptIn(ctx, in.OrgID, string(in.Feature), in.Enabled, in.UserID)
	if err != nil {
		return OptIn{}, err
	}
	s.remember(in.Feature, in.OrgID, row.Enabled)
	return optInOf(row), nil
}

// OptedIn reports whether orgID's owners or admins turned f on: the answer
// featuregate.NewOptIn admits by, cached for CacheTTL. A feature outside
// featuregate.SelfServe is never on. An outage is an error, never "no", and
// is not cached.
func (s *service) OptedIn(ctx context.Context, f featuregate.Feature, orgID string) (bool, error) {
	if orgID == "" || !slices.Contains(featuregate.SelfServe, f) {
		return false, nil
	}
	k := cacheKey{feature: f, orgID: orgID}
	s.mu.Lock()
	a, ok := s.answers[k]
	s.mu.Unlock()
	if ok && s.now().Before(a.expires) {
		return a.on, nil
	}
	got, err := s.Get(ctx, f, orgID)
	if err != nil {
		return false, err
	}
	return got.Enabled, nil
}

// OptedInOrgs returns enabled candidates; the gate still checks live membership
// and credential binding for each. Listing errors are never cached.
func (s *service) OptedInOrgs(ctx context.Context, f featuregate.Feature) ([]string, error) {
	if !slices.Contains(featuregate.SelfServe, f) {
		return nil, nil
	}
	if s.deps.Writes == nil {
		return nil, ErrUnavailable
	}
	return s.deps.Writes.ListOptedInOrgs(ctx, string(f))
}

func (s *service) remember(f featuregate.Feature, orgID string, on bool) {
	s.mu.Lock()
	s.answers[cacheKey{feature: f, orgID: orgID}] = cached{on: on, expires: s.now().Add(CacheTTL)}
	s.mu.Unlock()
}

func optInOf(r *store.OrgFeatureOptIn) OptIn {
	return OptIn{
		OrgID:     r.OrgID,
		Feature:   featuregate.Feature(r.Feature),
		Enabled:   r.Enabled,
		UpdatedBy: r.UpdatedBy,
		UpdatedAt: r.UpdatedAt,
	}
}
