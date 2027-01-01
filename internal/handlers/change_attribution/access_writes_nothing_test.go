package change_attribution_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/pipeline"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/pipeline/pipelinestore"
	"github.com/reliant-labs/reliant/internal/store"
)

// oneToken is everyone's GitHub token.
type oneToken struct{}

func (oneToken) Token(context.Context, string) (string, error) { return "tok", nil }

// admins is members with everyone an admin: the most a page load could be
// turned into.
type admins struct{ members }

func (admins) DefaultOrg(context.Context, string) (string, error) { return "", nil }

func (admins) RoleFresh(context.Context, string, string) (string, bool, error) {
	return orgs.RoleAdmin, true, nil
}

// A stored access grant is more than what a person can see: it routes the
// repository's events to their triggers, and lets an admin enrol the
// repository in the pipeline. Opening a release page asks GitHub the same
// questions a refresh does, and must cause neither. So with the real
// refresher behind the page, the table stays as it was.
func TestOpeningThePageGrantsNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	var asked atomic.Int32
	srv := netguardtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		switch r.URL.Path {
		case "/user":
			fmt.Fprintf(w, `{"id": %s}`, otherGitHubID)
		case "/user/installations":
			fmt.Fprintf(w, `{"installations": [{"id": %s}]}`, install)
		case "/user/installations/" + install + "/repositories":
			fmt.Fprintf(w, `{"repositories": [{"id": %s, "full_name": %q}]}`, repoID, repoName)
		default:
			http.NotFound(w, r)
		}
	}))
	refresher := ghaccess.New(store.NewIntegrationEventAccessExtStore(e.repo.ORM()), store.NewIntegrationAccessRefreshExtStore(e.repo.ORM()),
		oneToken{}, ghaccess.Options{APIBaseURL: srv.URL, HTTPClient: srv.Client()})
	svc := e.service(refresher)

	e.exec(`INSERT INTO projects (id, name, path, user_id, created_at, updated_at, last_active, org_id)
		VALUES ('p-tom', 'p-tom', '/srv/p-tom', ?, now(), now(), now(), ?)`, teammate, org)
	require.NoError(t, store.InsertTrigger(ctx, e.repo.ORM(), &core.Trigger{
		ID: "on-push", UserID: teammate, ProjectID: "p-tom", Name: "on push", Kind: core.TriggerKindIntegration, Enabled: true,
		Workflow: "agent", Config: json.RawMessage(`{"integration":"github"}`), CreatedAt: e.clock(), UpdatedAt: e.clock(),
	}))
	pipelines, err := pipeline.New(pipeline.Deps{
		Logger: testkit.DiscardLogger(), Config: &config.Config{}, Pipeline: &configv1.PipelineConfig{Enabled: true},
		Store: pipelinestore.WithRepo(e.repo), Queue: store.NewPipelineQueueExtStore(e.repo.ORM()), Now: e.clock,
	})
	require.NoError(t, err)

	rows := func() (grants, refreshes int) {
		require.NoError(t, e.repo.ORM().Bun().NewRaw(`SELECT (SELECT count(*) FROM integration_event_access),
			(SELECT count(*) FROM integration_access_refresh)`).Scan(ctx, &grants, &refreshes))
		return grants, refreshes
	}
	routed := func() int {
		got, err := store.ListAccessRoutedTriggers(ctx, e.repo.ORM(), "github", install, repoID, e.clock().Add(-core.IntegrationAccessFreshness))
		require.NoError(t, err)
		return len(got)
	}
	enrol := func() error {
		_, err := pipelines.EnrolRepository(personIn(teammate, admins{}), connect.NewRequest(&pb.EnrolRepositoryRequest{ProjectId: "p-tom", Repository: repoName}))
		return err
	}

	e.chat("c", org, "agent")
	e.link("c", "", 7, core.ChatPRLinkIntegration)
	got, err := ask(personIn(teammate, admins{}), svc, org, 7)
	require.NoError(t, err)
	require.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED, got.GetTeam(), "GitHub was asked, and said yes")
	require.Len(t, got.GetContributions(), 1)
	require.Equal(t, int32(3), asked.Load())

	grants, refreshes := rows()
	assert.Zero(t, grants, "integration_event_access")
	assert.Zero(t, refreshes, "integration_access_refresh")
	assert.Zero(t, routed(), "the repository's events do not reach the reader's trigger")
	err = enrol()
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	reason, _ := svcerr.ReasonOf(err)
	assert.Equal(t, pipeline.ReasonNoRepositoryAccess, reason, "nor can they enrol it")

	// The same refresher's refresh does all three, so the checks above can fail.
	require.NoError(t, refresher.Refresh(ctx, teammate))
	grants, _ = rows()
	assert.Equal(t, 1, grants)
	assert.Equal(t, 1, routed())
	assert.NoError(t, enrol())
}

// The other direction: what a trigger already receives is not taken away by a
// page load, whether GitHub answers with fewer repositories, refuses the token
// or fails. A refresh drops grants on the first two.
func TestOpeningThePageRemovesNothing(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status int
		repos  string
		want   pb.TeamContributions
		// kept is whether the refresher's own refresh keeps the grant: where it
		// does not, the checks below can fail.
		kept bool
	}{
		"fewer repositories": {status: http.StatusOK, repos: `[]`, want: pb.TeamContributions_TEAM_CONTRIBUTIONS_NO_REPOSITORY_ACCESS},
		"token refused":      {status: http.StatusUnauthorized, want: pb.TeamContributions_TEAM_CONTRIBUTIONS_GITHUB_NOT_CONNECTED},
		"GitHub fails":       {status: http.StatusBadGateway, want: pb.TeamContributions_TEAM_CONTRIBUTIONS_CHECK_FAILED, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			ctx := context.Background()
			srv := netguardtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				switch r.URL.Path {
				case "/user":
					fmt.Fprintf(w, `{"id": %s}`, otherGitHubID)
				case "/user/installations":
					fmt.Fprintf(w, `{"installations": [{"id": %s}]}`, install)
				default:
					fmt.Fprintf(w, `{"repositories": %s}`, tc.repos)
				}
			}))
			refresher := ghaccess.New(store.NewIntegrationEventAccessExtStore(e.repo.ORM()), store.NewIntegrationAccessRefreshExtStore(e.repo.ORM()),
				oneToken{}, ghaccess.Options{APIBaseURL: srv.URL, HTTPClient: srv.Client()})
			require.NoError(t, store.InsertTrigger(ctx, e.repo.ORM(), &core.Trigger{
				ID: "on-push", UserID: teammate, ProjectID: "p", Name: "on push", Kind: core.TriggerKindIntegration, Enabled: true,
				Workflow: "agent", Config: json.RawMessage(`{"integration":"github"}`), CreatedAt: e.clock(), UpdatedAt: e.clock(),
			}))
			// Too old for the page, which so asks GitHub, and still routing.
			e.grant(teammate, otherGitHubID, e.clock().Add(-45*time.Minute))
			routed := func() int {
				got, err := store.ListAccessRoutedTriggers(ctx, e.repo.ORM(), "github", install, repoID, e.clock().Add(-core.IntegrationAccessFreshness))
				require.NoError(t, err)
				return len(got)
			}
			snapshot := func() (rows string) {
				require.NoError(t, e.repo.ORM().Bun().NewRaw(`SELECT coalesce(string_agg(a::text, E'\n' ORDER BY a::text), '')
					FROM integration_event_access a`).Scan(ctx, &rows))
				return rows
			}
			before := snapshot()
			require.Equal(t, 1, routed())

			got, err := ask(person(teammate), e.service(refresher), org, 7)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.GetTeam(), "GitHub was asked")
			assert.Equal(t, before, snapshot(), "no row removed, added or restamped")
			assert.Equal(t, 1, routed(), "the trigger still receives the repository's events")

			_ = refresher.Refresh(ctx, teammate)
			assert.Equal(t, tc.kept, routed() == 1, "a refresh does change routing")
		})
	}
}
