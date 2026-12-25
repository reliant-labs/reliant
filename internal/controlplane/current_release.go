package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// DeployInternalService (control-plane), withheld from the exported contract
// like LLMPriceInternalService: Connect unary over plain HTTP+JSON, signed
// with this process's internal-service identity.
const getCurrentReleasePath = "/controlplane.v1.DeployInternalService/GetCurrentRelease"

var (
	// ErrCurrentReleaseUnsupported is a control plane without
	// DeployInternalService (or without a release ledger), or an adapter
	// with no internal-service identity to call it with.
	ErrCurrentReleaseUnsupported = errors.New("controlplane: current releases are not available")
	// ErrEnvironmentNotFound is an org with no live environment of that
	// project and name. control-plane answers another org's environment the
	// same.
	ErrEnvironmentNotFound = errors.New("controlplane: no such environment in the organization")
)

// ReleaseCommitState is how far a recorded commit can be trusted as the
// bytes that run (controlplane.v1.ReleaseCommitState).
type ReleaseCommitState int

const (
	// ReleaseCommitUnknown: no commit was recorded. It is also the state of
	// a value this adapter does not know.
	ReleaseCommitUnknown ReleaseCommitState = iota
	// ReleaseCommitClean: the commit is known and its tree was clean.
	ReleaseCommitClean
	// ReleaseCommitDirty: built from uncommitted changes on top of the
	// commit; the bytes are no commit's.
	ReleaseCommitDirty
)

// ReleaseCommit is one repository's commit as the release ledger recorded
// it.
type ReleaseCommit struct {
	// Repo is the canonical remote ("github.com/reliant-labs/control-plane");
	// empty when not recorded.
	Repo string
	// Commit is full hex, or a 12-hex abbreviation where only one was
	// recorded; empty when State is ReleaseCommitUnknown.
	Commit string
	Tag    string
	State  ReleaseCommitState
}

// ReleaseComponent is one source-pinned artifact of a release
// ("reliant-web"), built from Commit of Repo.
type ReleaseComponent struct {
	Name string
	ReleaseCommit
}

// ReleaseRecordedGate is recorded post-promotion deployment evidence.
type ReleaseRecordedGate struct {
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	Summary    string    `json:"summary"`
	FinishedAt time.Time `json:"finishedAt"`
}

// CurrentRelease is the release an environment's newest promotion binds it
// to, and the source commits it was built from.
type CurrentRelease struct {
	EnvironmentID string
	ReleaseID     string
	Version       string
	PromotionID   string
	// Targets is empty for a whole-release promotion; source pins alone
	// do not establish which components a scoped promotion moved.
	Targets       []string
	RecordedGates []ReleaseRecordedGate
	// PromotedAt is promote time, not rollout time.
	PromotedAt time.Time
	// Head is the project's own repository.
	Head ReleaseCommit
	// Components are the release's source-pinned artifacts, by name.
	Components []ReleaseComponent
	// ForgeVersion and Forge are the forge that rendered the release; Forge
	// is ReleaseCommitUnknown unless ForgeVersion is a Go pseudo-version.
	ForgeVersion string
	Forge        ReleaseCommit
}

// GetCurrentRelease is Service.GetCurrentRelease.
func (c *client) GetCurrentRelease(ctx context.Context, orgID, project, environment string) (*CurrentRelease, error) {
	type commitJSON struct {
		Repo   string    `json:"repo"`
		Commit string    `json:"commit"`
		Tag    string    `json:"tag"`
		State  stateJSON `json:"state"`
	}
	var out struct {
		EnvironmentID string `json:"environmentId"`
		Release       *struct {
			ReleaseID     string                `json:"releaseId"`
			Version       string                `json:"version"`
			PromotionID   string                `json:"promotionId"`
			Targets       []string              `json:"targets"`
			RecordedGates []ReleaseRecordedGate `json:"recordedGates"`
			PromotedAt    *time.Time            `json:"promotedAt"`
			Head          commitJSON            `json:"head"`
			Components    []struct {
				Name   string    `json:"name"`
				Repo   string    `json:"repo"`
				Commit string    `json:"commit"`
				State  stateJSON `json:"state"`
			} `json:"components"`
			ForgeVersion string     `json:"forgeVersion"`
			Forge        commitJSON `json:"forge"`
		} `json:"release"`
	}
	in := map[string]string{"orgId": orgID, "project": project, "environment": environment}
	err := c.internalCall(ctx, getCurrentReleasePath, in, &out, 1<<20)
	var refusal *ProjectOrgMoveError
	switch {
	case errors.Is(err, ErrProjectOrgMoveUnsupported):
		return nil, ErrCurrentReleaseUnsupported
	case errors.As(err, &refusal) && refusal.Code == "not_found":
		return nil, ErrEnvironmentNotFound
	case err != nil:
		return nil, err
	}
	if out.Release == nil {
		// Nothing was ever promoted to the environment.
		return nil, nil
	}
	r := out.Release
	cr := &CurrentRelease{
		EnvironmentID: out.EnvironmentID,
		ReleaseID:     r.ReleaseID,
		Version:       r.Version,
		PromotionID:   r.PromotionID,
		Targets:       r.Targets,
		RecordedGates: r.RecordedGates,
		Head:          ReleaseCommit{Repo: r.Head.Repo, Commit: r.Head.Commit, Tag: r.Head.Tag, State: r.Head.State.state()},
		ForgeVersion:  r.ForgeVersion,
		Forge:         ReleaseCommit{Repo: r.Forge.Repo, Commit: r.Forge.Commit, Tag: r.Forge.Tag, State: r.Forge.State.state()},
	}
	if r.PromotedAt != nil {
		cr.PromotedAt = *r.PromotedAt
	}
	for _, comp := range r.Components {
		cr.Components = append(cr.Components, ReleaseComponent{Name: comp.Name,
			ReleaseCommit: ReleaseCommit{Repo: comp.Repo, Commit: comp.Commit, State: comp.State.state()}})
	}
	return cr, nil
}

// stateJSON is a ReleaseCommitState as proto3 JSON writes an enum: its name,
// or (from a writer set to) its number. Absent is the zero value,
// UNSPECIFIED.
type stateJSON string

func (s *stateJSON) UnmarshalJSON(b []byte) error {
	if bytes.Equal(b, []byte("null")) {
		*s = ""
		return nil
	}
	var name string
	if err := json.Unmarshal(b, &name); err == nil {
		*s = stateJSON(name)
		return nil
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*s = stateJSON(strconv.Itoa(n))
	return nil
}

// state maps the wire value; anything not CLEAN or DIRTY (UNSPECIFIED, a
// value added after this adapter) is unknown, never trusted as clean.
func (s stateJSON) state() ReleaseCommitState {
	switch s {
	case "RELEASE_COMMIT_STATE_CLEAN", "1":
		return ReleaseCommitClean
	case "RELEASE_COMMIT_STATE_DIRTY", "2":
		return ReleaseCommitDirty
	}
	return ReleaseCommitUnknown
}
