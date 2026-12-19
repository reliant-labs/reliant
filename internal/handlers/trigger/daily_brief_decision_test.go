package trigger

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/stretchr/testify/require"
)

// Hold the first decision just after it owns the database lock. The second
// request must enter the same mechanism before the first may proceed.
type gatedBriefChoices struct {
	BriefChoices
	calls     atomic.Int32
	acquired  chan struct{}
	competing chan struct{}
	proceed   chan struct{}
}

func (g *gatedBriefChoices) LockBriefDecision(ctx context.Context, user string) (func(), error) {
	n := g.calls.Add(1)
	if n == 2 {
		close(g.competing)
	}
	release, err := g.BriefChoices.LockBriefDecision(ctx, user)
	if err != nil {
		return nil, err
	}
	if n == 1 {
		close(g.acquired)
		select {
		case <-g.proceed:
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		}
	}
	return release, nil
}

func TestBriefConcurrentDecisions(t *testing.T) {
	for _, name := range []string{"on/on", "auto/on", "auto/off", "failed-auto/off"} {
		t.Run(name, func(t *testing.T) {
			env := briefEnv(t)
			gate := &gatedBriefChoices{BriefChoices: env.deps.BriefChoices, acquired: make(chan struct{}), competing: make(chan struct{}), proceed: make(chan struct{})}
			env.configure(t, func(d *Deps) { d.BriefChoices = gate })
			if name == "failed-auto/off" {
				env.backend.syncErr = errors.New("create unavailable")
			}
			choose := func(on bool) error {
				_, err := env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(&reliantv1.ChooseDailyBriefRequest{On: on, ProjectId: env.projectID}))
				return err
			}
			first := make(chan error, 1)
			go func() {
				if name == "on/on" {
					first <- choose(true)
					return
				}
				_, err := env.svc.EnsureDefaultBrief(env.ctx, "UTC")
				first <- err
			}()
			<-gate.acquired
			second := make(chan error, 1)
			off := name == "auto/off" || name == "failed-auto/off"
			go func() { second <- choose(!off) }()
			<-gate.competing
			close(gate.proceed)
			if name == "failed-auto/off" {
				require.Error(t, <-first)
			} else {
				require.NoError(t, <-first)
			}
			require.NoError(t, <-second)
			briefs := env.briefs(t)
			if name == "failed-auto/off" {
				require.Empty(t, briefs)
			} else {
				require.Len(t, briefs, 1)
				require.Equal(t, !off, briefs[0].Enabled)
			}
			if off {
				require.Equal(t, BriefChoiceOff, env.briefChoice(t))
			} else {
				require.Equal(t, BriefChoiceOn, env.briefChoice(t))
			}
		})
	}
}

func TestBriefRecoversAbandonedDecision(t *testing.T) {
	env := briefEnv(t)
	// Simulate an older process exiting after persisting its auto claim but
	// before creating any trigger. The replacement must finish the work.
	require.NoError(t, env.svc.recordBriefChoice(env.ctx, env.userID, BriefChoiceAuto))
	got, err := env.svc.EnsureDefaultBrief(env.ctx, "UTC")
	require.NoError(t, err)
	require.Equal(t, DefaultBriefCreated, got)
	require.Len(t, env.briefs(t), 1)
}

func TestChooseExistingBriefRequiresAuthorization(t *testing.T) {
	env := briefEnv(t)
	env.withOrgs(t)
	acme := "acme"
	project := env.orgProject(t, &acme)
	_, err := env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(&reliantv1.ChooseDailyBriefRequest{On: true, ProjectId: project}))
	require.NoError(t, err)
	removed := orgs.New(leftAcmeSource{})
	live := orgs.New(triggerOrgSource{})
	for _, on := range []bool{true, false} {
		for _, membership := range []*orgs.Resolver{removed, live} {
			env.configure(t, func(d *Deps) { d.Orgs = membership })
			ctx := authz.WithMembership(context.WithValue(context.Background(), auth.UserIDContextKey, env.userID), membership)
			if membership == live {
				ctx = auth.WithMachineToken(ctx, &fat.Principal{OrgID: "home", ActingUserID: env.userID})
			}
			resp, err := env.svc.ChooseDailyBrief(ctx, connect.NewRequest(&reliantv1.ChooseDailyBriefRequest{On: on, ProjectId: project}))
			require.Error(t, err)
			require.Nil(t, resp)
		}
	}
}
