// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

type currentReleasesFunc func(ctx context.Context, orgID, project, environment string) (*controlplane.CurrentRelease, error)

func (f currentReleasesFunc) GetCurrentRelease(ctx context.Context, orgID, project, environment string) (*controlplane.CurrentRelease, error) {
	return f(ctx, orgID, project, environment)
}

// The control plane's release reads as the waits' Release: head first,
// then the pinned artifacts, then forge, each commit's state kept; its
// refusals as the conditions' errors.
func TestWaitReleases(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	var asked []string
	r := waitReleases{ControlPlane: currentReleasesFunc(func(_ context.Context, orgID, project, env string) (*controlplane.CurrentRelease, error) {
		asked = []string{orgID, project, env}
		return &controlplane.CurrentRelease{ReleaseID: "rel-1", Version: "v1.58.1", PromotedAt: at,
			Targets:       []string{"api"},
			RecordedGates: []controlplane.ReleaseRecordedGate{{Name: "apply", Status: "passed", Summary: "applied", FinishedAt: at}},
			Head:          controlplane.ReleaseCommit{Repo: "github.com/reliant-labs/control-plane", Commit: "c0ffee", State: controlplane.ReleaseCommitClean},
			Components: []controlplane.ReleaseComponent{{Name: "reliant-web",
				ReleaseCommit: controlplane.ReleaseCommit{Repo: "github.com/reliant-labs/reliant", Commit: "abc", State: controlplane.ReleaseCommitDirty}}},
			Forge: controlplane.ReleaseCommit{State: controlplane.ReleaseCommitUnknown},
		}, nil
	})}
	got, err := r.CurrentRelease(context.Background(), "org-1", "control-plane", "prod")
	require.NoError(t, err)
	assert.Equal(t, []string{"org-1", "control-plane", "prod"}, asked)
	assert.Equal(t, &conditions.Release{ID: "rel-1", Version: "v1.58.1", PromotedAt: at,
		Targets:       []string{"api"},
		RecordedGates: []conditions.ReleaseRecordedGate{{Name: "apply", Status: "passed", Summary: "applied", FinishedAt: at}},
		Components: []conditions.ReleaseComponent{
			{Name: conditions.ComponentHead, Repo: "github.com/reliant-labs/control-plane", Commit: "c0ffee", State: conditions.ReleaseCommitClean},
			{Name: "reliant-web", Repo: "github.com/reliant-labs/reliant", Commit: "abc", State: conditions.ReleaseCommitDirty},
			{Name: conditions.ComponentForge, State: conditions.ReleaseCommitUnknown},
		}}, got)

	for cpErr, want := range map[error]error{
		controlplane.ErrCurrentReleaseUnsupported: conditions.ErrUnsupported,
		controlplane.ErrEnvironmentNotFound:       conditions.ErrEnvNotFound,
	} {
		r := waitReleases{ControlPlane: currentReleasesFunc(func(context.Context, string, string, string) (*controlplane.CurrentRelease, error) {
			return nil, cpErr
		})}
		_, err := r.CurrentRelease(context.Background(), "org-1", "cp", "prod")
		assert.ErrorIs(t, err, want)
	}
	outage := errors.New("unavailable")
	r = waitReleases{ControlPlane: currentReleasesFunc(func(context.Context, string, string, string) (*controlplane.CurrentRelease, error) {
		return nil, outage
	})}
	_, err = r.CurrentRelease(context.Background(), "org-1", "cp", "prod")
	assert.ErrorIs(t, err, outage)
	assert.False(t, conditions.IsHard(err))
}
