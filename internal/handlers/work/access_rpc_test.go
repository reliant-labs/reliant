// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	handler "github.com/reliant-labs/reliant/internal/handlers/work"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/work"
)

// GetWorkAccess is how a client that cannot list orgs (the CLI, with an rlat_
// token) learns its org, who it is and where the app is.

// defaults is the membership the server's middleware puts on a request, with a
// default org.
type defaults struct {
	controlPlane
	org string
	err error
}

func (d defaults) DefaultOrg(context.Context, string) (string, error) { return d.org, d.err }

func accessService(t *testing.T) *handler.Service {
	t.Helper()
	env := storetest.New(t)
	domain, err := work.New(work.Deps{DB: env.ORM, Gate: featuregate.NewEntitled(controlPlane{}, controlPlane{}), Membership: controlPlane{}})
	require.NoError(t, err)
	svc, err := handler.New(handler.Deps{
		Logger: slog.Default(), Config: &config.Config{}, Domain: domain,
		Notifications: &configv1.NotificationsConfig{AppUrl: "https://app.example.test/"},
	})
	require.NoError(t, err)
	return svc
}

func TestWorkRPC_AccessNamesTheCallersOrg(t *testing.T) {
	s := accessService(t)
	want := &pb.GetWorkAccessResponse{Enabled: true, OrgId: org, UserId: alice, AppUrl: "https://app.example.test"}
	same := func(got *pb.GetWorkAccessResponse) {
		t.Helper()
		assert.Equal(t, want.String(), got.String())
	}

	// A named org, the org a token is bound to, and a session's default one.
	same(rpc(t, accessToken(alice, org), s.GetWorkAccess, &pb.GetWorkAccessRequest{OrgId: org}))
	same(rpc(t, accessToken(alice, org), s.GetWorkAccess, &pb.GetWorkAccessRequest{}))
	same(rpc(t, authz.WithMembership(session(alice), defaults{org: org}), s.GetWorkAccess, &pb.GetWorkAccessRequest{}))

	// Every refusal reads the same: nothing but "not enabled".
	refused := func(ctx context.Context, orgID string) {
		t.Helper()
		got := rpc(t, ctx, s.GetWorkAccess, &pb.GetWorkAccessRequest{OrgId: orgID})
		assert.Equal(t, (&pb.GetWorkAccessResponse{}).String(), got.String())
	}
	refused(accessToken(alice, otherOrg), org) // a token of another org
	refused(accessToken(alice, org), otherOrg) // an org the token cannot reach
	refused(accessToken("mallory", org), "")   // not a member of the token's org
	refused(session(alice), "org-nobody")      // no such org
	refused(session(alice), "")                // no orgs in the deployment
	refused(authz.WithMembership(session(alice), defaults{}), "")

	// A default org that cannot be read is an outage, never a guess.
	_, err := s.GetWorkAccess(authz.WithMembership(session(alice), defaults{err: errors.New("down")}), connect.NewRequest(&pb.GetWorkAccessRequest{}))
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
}
