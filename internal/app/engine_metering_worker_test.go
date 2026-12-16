// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// entitlingAuthority is a token authority that, like control-plane's
// AccessTokenInternalService, lists the orgs granted a feature.
type entitlingAuthority struct {
	tokenauthority.Authority // unused: only the grants are read
	orgs                     map[string][]string
	err                      error
}

func (a entitlingAuthority) ResolveEntitledOrgs(_ context.Context, feature string) ([]string, error) {
	return a.orgs[feature], a.err
}

// The worker meters an org's runs when the org holds the "engine"
// entitlement: asked of the org alone (no member), from the same grants the
// api-server's EngineGate reads, and failing closed.
func TestWorkerEngineSwitch(t *testing.T) {
	ctx := context.Background()
	granted := entitlingAuthority{orgs: map[string][]string{string(featuregate.Engine): {"org-a"}, string(featuregate.GTM): {"org-b"}}}
	for _, tc := range []struct {
		name      string
		authority tokenauthority.Authority
		org       string
		want      bool
	}{
		{name: "org granted Engine", authority: granted, org: "org-a", want: true},
		{name: "org granted another feature", authority: granted, org: "org-b"},
		{name: "org granted nothing", authority: granted, org: "org-c"},
		{name: "no org", authority: granted, org: ""},
		{name: "the grants cannot be read", authority: entitlingAuthority{err: errors.New("control plane unreachable")}, org: "org-a"},
		{name: "no control plane", authority: nil, org: "org-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			on, err := workerEngineSwitch(TemporalWorkerDeps{Authority: tc.authority}).EngineEnabled(ctx, tc.org)
			require.NoError(t, err)
			require.Equal(t, tc.want, on)
		})
	}
}
