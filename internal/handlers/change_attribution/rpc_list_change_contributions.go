package change_attribution

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/telemetry"
)

const (
	// maxPullRequests bounds one request.
	maxPullRequests = 100
	// maxModels bounds the models named for one contribution.
	maxModels = 5
)

// ListChangeContributions returns the chats behind the named pull requests,
// each in the shape its reader may see: the owner's, or a member's of the same
// organization who can access the repository.
func (s *Service) ListChangeContributions(
	ctx context.Context,
	req *connect.Request[pb.ListChangeContributionsRequest],
) (*connect.Response[pb.ListChangeContributionsResponse], error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return nil, svcerr.Wrap(svcerr.Unauthenticated("user ID not found in context"))
	}
	repo, numbers, err := pullRequests(req.Msg)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	// One membership answer for every chat. It cannot name grants, so billing
	// is asked on ctx.
	rows := authz.WithMembershipOnce(ctx)
	orgID := strings.TrimSpace(req.Msg.GetOrgId())
	if orgID != "" {
		if err := orgs.RequireMember(rows, userID, orgID); err != nil {
			return nil, svcerr.Wrap(err)
		}
	}
	links, err := s.deps.Changes.ListChangeLinks(ctx, core.ChangeLinkQuery{
		Provider: core.ChatPRLinkGitHub, Repository: repo, Numbers: numbers,
		OwnerFreshAfter: s.now().Add(-core.IntegrationAccessFreshness),
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read who made the pull requests"))
	}
	// Checked whether or not there are links, so that neither the answer nor
	// the time it takes tells a caller without access that there are some.
	reachable, team := s.teamAccess(ctx, userID, orgID, repo)

	var (
		visible []visibleLink
		scopes  []core.ChangeScope
		others  bool
	)
	for _, l := range links {
		v := visibleLink{ChangeLink: l, own: authz.CanOwnChat(rows, userID, &l.Chat)}
		if !v.own && !teamMaySee(l, orgID, reachable) {
			continue
		}
		others = others || !v.own
		visible = append(visible, v)
		if scope := v.scope(); !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	usage := map[core.ChangeScope]core.ChangeUsage{}
	if len(scopes) > 0 {
		sums, err := s.deps.Changes.SumChangeUsage(ctx, orgID, scopes)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read what the pull requests cost"))
		}
		for _, u := range sums {
			usage[u.ChangeScope] = u
		}
	}
	// Asked of control-plane now, and any error is a no.
	billing := others && authz.RequireOrgScope(ctx, userID, orgID, string(fat.ScopeBillingRead)) == nil

	resp := &pb.ListChangeContributionsResponse{Team: team}
	for _, v := range visible {
		resp.Contributions = append(resp.Contributions, s.contribution(v, usage[v.scope()], billing))
	}
	return connect.NewResponse(resp), nil
}

// visibleLink is a link the caller may see, as the chat's owner or not.
type visibleLink struct {
	core.ChangeLink
	own bool
}

func (v visibleLink) scope() core.ChangeScope {
	return core.ChangeScope{ChatID: v.Chat.ID, RunID: v.RunID}
}

// teamMaySee reports whether a member of orgID whose GitHub account can access
// the repositories reachable may be told of l: a confirmed link of one of the
// organization's own chats, to a pull request of such a repository. A chat an
// Engine app runs for its end user is the app's, and is never shown.
func teamMaySee(l core.ChangeLink, orgID string, reachable []string) bool {
	if len(reachable) == 0 || orgID == "" || l.Chat.OrgID == nil || *l.Chat.OrgID != orgID {
		return false
	}
	if l.Chat.ProjectDeleted || l.Chat.EndUserID != nil {
		return false
	}
	// A name can have named a deleted repository before: a link that knows its
	// repository must be to one the caller can access.
	if l.RepositoryID != "" && !slices.Contains(reachable, l.RepositoryID) {
		return false
	}
	return l.Confirmed()
}

// contribution is v as its reader may see it. Everything only the owner may
// see is set in the owner's branch, and nowhere else.
func (s *Service) contribution(v visibleLink, u core.ChangeUsage, billing bool) *pb.ChangeContribution {
	out := &pb.ChangeContribution{
		PullRequestNumber: int32(v.PRNumber), //nolint:gosec // it matched an int32 of the request
		Models:            u.Models[:min(len(u.Models), maxModels)],
	}
	if v.Workflow != "" {
		out.Workflow = telemetry.WorkflowDisplayName(v.Workflow)
	}
	switch {
	case v.own:
		out.ChatId = &v.Chat.ID
		out.Unconfirmed = !v.Confirmed()
		out.Cost = s.cost(v, u.Owner)
	case billing && u.Org.Calls():
		out.Cost = s.cost(v, u.Org)
		out.Cost.OrgPaidOnly = true
	}
	return out
}

func (s *Service) cost(v visibleLink, spend core.ChangeSpend) *pb.ChangeCost {
	out := &pb.ChangeCost{
		CallsWithoutPrice: spend.CallsWithoutPrice,
		Partial:           v.Chat.CreatedAt.Before(s.now().Add(-db.LLMCallUsageRetention)),
		Shared:            v.SharedBy > 1,
	}
	if spend.USDNanos != nil {
		share := *spend.USDNanos / int64(max(v.SharedBy, 1))
		out.UsdNanos = &share
	}
	return out
}

// pullRequests is the request's repository, and its numbers each once.
func pullRequests(msg *pb.ListChangeContributionsRequest) (repo string, numbers []int, err error) {
	repo = strings.TrimSpace(msg.GetRepository())
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", nil, svcerr.InvalidArgument("repository must be owner/name")
	}
	asked := msg.GetPullRequestNumbers()
	if len(asked) == 0 || len(asked) > maxPullRequests {
		return "", nil, svcerr.InvalidArgument(fmt.Sprintf("name between 1 and %d pull requests, got %d", maxPullRequests, len(asked)))
	}
	for _, n := range asked {
		if n <= 0 {
			return "", nil, svcerr.InvalidArgument("a pull request number must be positive")
		}
		if !slices.Contains(numbers, int(n)) {
			numbers = append(numbers, int(n))
		}
	}
	return repo, numbers, nil
}
