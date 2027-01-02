package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Who can open a hosted app's project, as the control plane keeps it
// (AppAccessInternalService, testdata/app_access_internal.proto). The service
// is withheld from the exported contract, so this speaks Connect unary over
// plain HTTP+JSON, signed with this process's internal-service identity
// (Deps.Sign), as the project move does. A statement is the full state and is
// ordered by its version, so sending one again or late changes nothing.
const setAppAudiencePath = "/controlplane.v1.AppAccessInternalService/SetAppAudience"

// reasonAudienceAppNotFound is the x-forge-error-reason of an app the org does
// not have. A 404 without it is not that answer.
const reasonAudienceAppNotFound = "app_not_found"

// AppAudience is who can open a project (AppAudience).
type AppAudience string

const (
	// AppAudiencePrivate: its owner only.
	AppAudiencePrivate AppAudience = "APP_AUDIENCE_PRIVATE"
	// AppAudiencePeople: its owner and the people chosen.
	AppAudiencePeople AppAudience = "APP_AUDIENCE_PEOPLE"
	// AppAudienceOrg: everyone in the org.
	AppAudienceOrg AppAudience = "APP_AUDIENCE_ORG"
)

// AppAudienceStatement is the full statement of who can open the project one
// app belongs to.
type AppAudienceStatement struct {
	OrgID, AppID string
	// ProjectID and OwnerUserID (the IdP subject) are "" when the app is linked
	// to no project.
	ProjectID, OwnerUserID string
	Audience               AppAudience
	// ReaderUserIDs (IdP subjects) are read only for AppAudiencePeople.
	ReaderUserIDs []string
	// Version orders statements about one app.
	Version int64
	// ChosenByPerson: a person chose this project for the app.
	ChosenByPerson bool
}

// AppAudienceOutcome is what the control plane did with a statement
// (SetAppAudienceOutcome, without its prefix).
type AppAudienceOutcome string

const (
	// AppAudienceApplied: stored.
	AppAudienceApplied AppAudienceOutcome = "APPLIED"
	// AppAudienceStale: the version is not newer than what is stored.
	AppAudienceStale AppAudienceOutcome = "STALE"
	// AppAudienceHeldPrivate: no person chose this other project, so the app
	// keeps its previous one and is private to that owner.
	AppAudienceHeldPrivate AppAudienceOutcome = "HELD_PRIVATE"
)

var (
	// ErrAppAudienceUnsupported is a control plane without the service, or an
	// adapter with no internal-service identity. What waits on it is retried,
	// never dropped.
	ErrAppAudienceUnsupported = errors.New("controlplane: telling who can open an app is not available")
	// ErrAppAudienceAppNotFound: the org has no app with that id.
	ErrAppAudienceAppNotFound = errors.New("controlplane: the organization has no such app")
	// ErrAppAudienceUnreachable: the call got no answer at all.
	ErrAppAudienceUnreachable = errors.New("controlplane: the control plane did not answer")
)

// SetAppAudience stores who can open the project an app belongs to.
func (c *client) SetAppAudience(ctx context.Context, s AppAudienceStatement) (AppAudienceOutcome, error) {
	readers := s.ReaderUserIDs
	if readers == nil {
		readers = []string{}
	}
	in := map[string]any{
		"orgId": s.OrgID, "appId": s.AppID, "projectId": s.ProjectID, "ownerUserId": s.OwnerUserID,
		"audience": s.Audience, "readerUserIds": readers,
		// protojson spells an int64 as a string.
		"version": strconv.FormatInt(s.Version, 10), "chosenByPerson": s.ChosenByPerson,
	}
	var out struct {
		Outcome string `json:"outcome"`
	}
	if err := c.internalCall(ctx, setAppAudiencePath, in, &out, 1<<16); err != nil {
		var answered *ProjectOrgMoveError
		switch {
		case errors.Is(err, ErrProjectOrgMoveUnsupported):
			return "", ErrAppAudienceUnsupported
		case !errors.As(err, &answered):
			return "", fmt.Errorf("%w: %w", ErrAppAudienceUnreachable, err)
		case answered.Code == "not_found" && answered.Reason == reasonAudienceAppNotFound:
			return "", ErrAppAudienceAppNotFound
		}
		return "", fmt.Errorf("controlplane: SetAppAudience refused (%s): %w", answered.Code, err)
	}
	outcome := AppAudienceOutcome(strings.TrimPrefix(out.Outcome, "SET_APP_AUDIENCE_OUTCOME_"))
	switch outcome {
	case AppAudienceApplied, AppAudienceStale, AppAudienceHeldPrivate:
		return outcome, nil
	}
	return "", fmt.Errorf("controlplane: SetAppAudience answered with no outcome (%q)", out.Outcome)
}
