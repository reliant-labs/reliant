// Copyright (c) 2026 Reliant Labs

package memory

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/memory/memscope"
	"github.com/reliant-labs/reliant/internal/store"
)

// ShareSettingCacheTTL bounds how long a process trusts an org's "Share
// learned project facts with the team" switch it read. The switch applies at
// READ time to facts already written (owner decision O3), so flipping it
// hides or reveals unpromoted agent facts within this long, in both
// directions, with nothing to backfill.
const ShareSettingCacheTTL = 60 * time.Second

// shareCache is the per-process cache of org sharing switches.
type shareCache struct {
	mu      sync.Mutex
	answers map[string]shareAnswer
}

type shareAnswer struct {
	share   bool
	expires time.Time
}

// ScopeFor resolves what req.ActorUserID may read in req's context, and is
// the ONLY constructor of a ReadScope (MEMORY_DESIGN.md §4.4). Every memory
// read and write goes through the scope it returns, so the no-leak rule
// lives here and in the one SQL predicate that applies it
// (store.memoryScopePredicate):
//
//   - A chat the actor may not read fails closed (NotFound).
//   - An end user's chat has no shared memory: an empty scope marked
//     EndUser, whatever the actor owns (authz.ChatEndUser).
//   - Personal facts are readable only in a chat the actor owns that no one
//     else can see (not shared, no member granted on it), or on the actor's own
//     surfaces (no chat); in a chat of an org, only the personal facts
//     learned in that org or in none.
//   - Project and repo facts: the chat's (or the named, or all the actor's)
//     projects that authz lets the actor read; repo facts also through the
//     same repository in another project the actor can read. An agent-learned,
//     unpromoted fact is the author's alone while its project's org does not
//     share learned facts (checked now, cached ShareSettingCacheTTL).
//   - Org facts: the chat's org (or, with no chat, the actor's default org
//     and their credential's, from the membership source, plus the orgs of
//     their projects and facts) while the actor is a live member, whether
//     or not they own anything there; proposals only
//     to their owner and, in the review, the org's administrators.
//   - Memory turned off for the actor: an empty scope, which reads nothing.
//
// Namespaces are relevance, not security: req.Namespaces overrides the
// thread's policy, and the scope still decides what is visible.
func (s *service) ScopeFor(ctx context.Context, req ScopeRequest) (ReadScope, error) {
	if s.deps.DB == nil {
		return ReadScope{}, ErrUnavailable
	}
	actor := trimmed(req.ActorUserID)
	if actor == "" {
		return ReadScope{}, svcerr.InvalidArgument("actor_user_id is required")
	}
	settings, err := s.userSettings(ctx, actor)
	if err != nil {
		return ReadScope{}, err
	}
	if settings.Mode == ModeOff {
		return memscope.Seal(memscope.Grant{Actor: actor, Empty: true}), nil
	}
	g := memscope.Grant{Actor: actor}
	switch {
	case req.Namespaces != nil:
		if err := ValidateNamespaces(req.Namespaces); err != nil {
			return ReadScope{}, svcerr.InvalidArgument(err.Error())
		}
		g.Namespaces = slices.Clone(req.Namespaces)
	case req.Review:
		g.AllNamespaces = true
	default:
		pol, err := s.policyFor(ctx, req.ChatID, req.ThreadID)
		if err != nil {
			return ReadScope{}, err
		}
		g.Namespaces = pol.Read
	}
	// A read here is shaped for whoever reads it, so a viewer of a shared
	// chat or project is admitted as one (authz.WithViewerReads).
	ctx = authz.WithViewerReads(ctx)
	var projects []*core.Project
	switch {
	case req.Review:
		projects, err = s.reviewGrant(ctx, &g)
	case req.ChatID != "":
		projects, err = s.chatGrant(ctx, &g, req.ChatID)
	case req.ProjectID != "":
		projects, err = s.projectGrant(ctx, &g, req.ProjectID)
	default:
		projects, err = s.ownSurfacesGrant(ctx, &g)
	}
	if err != nil {
		return ReadScope{}, err
	}
	if err := s.fanoutGrant(ctx, &g, projects); err != nil {
		return ReadScope{}, err
	}
	// Personal eligibility never overrides the credential's identity or org.
	g.Personal = g.Personal && authz.CanAccessPersonal(ctx, actor, actor)
	if org, bound := authz.CredentialOrg(ctx); bound {
		g.PersonalOrg = &org
	}
	return memscope.Seal(g), nil
}

// policyFor is the memory policy a thread ran under (memory_thread_policies,
// written where call_llm resolves it); a thread with none, or of another
// chat, is general.
func (s *service) policyFor(ctx context.Context, chatID, threadID string) (Policy, error) {
	if chatID == "" || threadID == "" {
		return DefaultPolicy(), nil
	}
	row, err := store.GetMemoryThreadPolicyByID(ctx, s.deps.DB, threadID)
	if svcerr.IsNotFound(err) {
		return DefaultPolicy(), nil
	}
	if err != nil {
		return Policy{}, err
	}
	if row.ChatID != chatID || ValidateNamespaces(row.ReadNamespaces) != nil || !slices.Contains(row.ReadNamespaces, row.WriteNamespace) {
		return DefaultPolicy(), nil
	}
	return Policy{Read: slices.Clone(row.ReadNamespaces), Write: row.WriteNamespace}, nil
}

// readableProjects loads ids and keeps the ones authz lets actor read.
func (s *service) readableProjects(ctx context.Context, actor string, ids []string) ([]*core.Project, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := store.ListProjectsByIDs(ctx, s.deps.DB, ids)
	if err != nil {
		return nil, err
	}
	// Each project decided once; a viewer of a shared one, or a person named
	// on it, reads its team memory, which the store's predicate shapes (never
	// a personal fact).
	ctx = authz.PrefetchProjectGrants(ctx, actor, rows)
	out := make([]*core.Project, 0, len(rows))
	for _, p := range rows {
		if _, err := authz.ReadProjectAccess(ctx, actor, p); err == nil {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b *core.Project) int { return compareStrings(a.ID, b.ID) })
	return out, nil
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// memberOrgs keeps the orgs actor is a live member of.
func memberOrgs(ctx context.Context, actor string, orgs []string) []string {
	var out []string
	for _, o := range orgs {
		if o != "" && !slices.Contains(out, o) && authz.OrgMemberDenial(ctx, actor, o) == nil {
			out = append(out, o)
		}
	}
	return out
}

// membershipOrgs are the orgs the membership source (control-plane, through
// authz) names for actor: the org their credential acts in and their default
// org. Candidates only; memberOrgs keeps the ones actor is a live member of.
// A default org that cannot be read narrows the scope, never fails it.
func (s *service) membershipOrgs(ctx context.Context, actor string) []string {
	var out []string
	if org, bound := authz.CredentialOrg(ctx); bound {
		out = append(out, org)
	}
	def, err := authz.DefaultOrg(ctx, actor)
	if err != nil && s.deps.Logger != nil {
		s.deps.Logger.WarnContext(ctx, "memory: could not read the default org; its org facts are left out of this scope", "user_id", actor, "error", err)
	}
	if def != "" {
		out = append(out, def)
	}
	return out
}

func projectIDs(ps []*core.Project) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.ID)
	}
	return out
}

func projectOrgs(ps []*core.Project) []string {
	var out []string
	for _, p := range ps {
		if p.OrgID != nil && !slices.Contains(out, *p.OrgID) {
			out = append(out, *p.OrgID)
		}
	}
	return out
}

func (s *service) chatGrant(ctx context.Context, g *memscope.Grant, chatID string) ([]*core.Project, error) {
	row, err := store.GetChatRow(ctx, s.deps.DB, chatID)
	if err != nil {
		if svcerr.IsNotFound(err) {
			return nil, svcerr.NotFound("chat")
		}
		return nil, err
	}
	access, err := authz.ReadChatAccess(ctx, g.Actor, row)
	if err != nil {
		return nil, svcerr.NotFound("chat")
	}
	// Shared memory belongs to the account, so an end user's chat neither
	// reads nor writes it.
	if authz.ChatEndUser(row) != "" {
		g.EndUser = true
		return nil, nil
	}
	cc, err := store.GetMemoryChatContext(ctx, s.deps.DB, chatID)
	if err != nil {
		return nil, err
	}
	// Personal memory only where no one else can read: a chat the actor owns
	// (and may still act in), unshared, with no member granted on it.
	g.Personal = cc.SeenOnlyByOwner && !access.Viewer()
	if row.OrgID != nil {
		org := *row.OrgID
		g.PersonalOrg = &org
		g.Orgs = memberOrgs(ctx, g.Actor, []string{org})
	}
	projects, err := s.readableProjects(ctx, g.Actor, cc.ProjectIDs)
	if err != nil {
		return nil, err
	}
	g.Projects = projectIDs(projects)
	return projects, nil
}

func (s *service) projectGrant(ctx context.Context, g *memscope.Grant, projectID string) ([]*core.Project, error) {
	projects, err := s.readableProjects(ctx, g.Actor, []string{projectID})
	if err != nil {
		return nil, err
	}
	if len(projects) == 0 {
		return nil, svcerr.NotFound("project")
	}
	g.Personal = true
	if p := projects[0]; p.OrgID != nil {
		org := *p.OrgID
		g.PersonalOrg = &org
		g.Orgs = memberOrgs(ctx, g.Actor, []string{org})
	}
	g.Projects = projectIDs(projects)
	return projects, nil
}

// ownSurfacesGrant is the actor reading their own memory with no chat (the
// Memory page, a run acting for its owner): every personal fact; the projects
// they own, those shared with the orgs below and those they were named on, in
// any org; and their orgs' facts. Their orgs are the ones membership names
// (membershipOrgs), those of what they own and those of the projects naming
// them, each kept only while they are a live member.
func (s *service) ownSurfacesGrant(ctx context.Context, g *memscope.Grant) ([]*core.Project, error) {
	own, err := store.ListProjects(ctx, s.deps.DB, core.ProjectFilters{UserID: g.Actor, All: true})
	if err != nil {
		return nil, err
	}
	factOrgs, err := store.ListMemoryOwnedOrgs(ctx, s.deps.DB, g.Actor)
	if err != nil {
		return nil, err
	}
	// Membership, not ownership, makes an org's facts readable: a member who
	// owns nothing in their org still reads its approved facts.
	named := append(s.membershipOrgs(ctx, g.Actor), projectOrgs(own)...)
	orgs := memberOrgs(ctx, g.Actor, append(named, factOrgs...))
	candidates := projectIDs(own)
	for _, org := range orgs {
		shared, err := store.ListSharedProjects(ctx, s.deps.DB, core.SharedProjectFilters{OrgID: org, ViewerUserID: g.Actor, Limit: 200})
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, projectIDs(shared)...)
	}
	// A name may be on a project of an org none of the above finds. It is
	// only a candidate: authz decides it like any other.
	namedOn, err := store.ProjectMemberProjectIDs(ctx, s.deps.DB, g.Actor)
	if err != nil {
		return nil, err
	}
	projects, err := s.readableProjects(ctx, g.Actor, append(candidates, namedOn...))
	if err != nil {
		return nil, err
	}
	g.Personal = true
	// Taken from the projects authz admitted, so a name that admits nothing (a
	// software credential, an org the person has left) adds no org's facts.
	g.Orgs = memberOrgs(ctx, g.Actor, append(orgs, projectOrgs(projects)...))
	g.Projects = projectIDs(projects)
	// The Memory page's Review tab shows an org's proposals to its
	// administrators, who approve them there.
	if err := s.adminGrant(ctx, g); err != nil {
		return nil, err
	}
	return projects, nil
}

// reviewGrant is the weekly review: the actor's own facts wherever they can
// still read them, plus the org proposals of every org they administer.
func (s *service) reviewGrant(ctx context.Context, g *memscope.Grant) ([]*core.Project, error) {
	g.OwnedOnly = true
	g.Personal = true
	ids, err := store.ListMemoryOwnedProjects(ctx, s.deps.DB, g.Actor)
	if err != nil {
		return nil, err
	}
	projects, err := s.readableProjects(ctx, g.Actor, ids)
	if err != nil {
		return nil, err
	}
	g.Projects = projectIDs(projects)
	owned, err := store.ListMemoryOwnedOrgs(ctx, s.deps.DB, g.Actor)
	if err != nil {
		return nil, err
	}
	g.Orgs = memberOrgs(ctx, g.Actor, owned)
	if err := s.adminGrant(ctx, g); err != nil {
		return nil, err
	}
	return projects, nil
}

// adminGrant adds the orgs with proposals awaiting approval that the actor
// administers: their proposals become readable.
func (s *service) adminGrant(ctx context.Context, g *memscope.Grant) error {
	proposals, err := store.ListMemoryProposalOrgs(ctx, s.deps.DB)
	if err != nil {
		return err
	}
	for _, org := range proposals {
		// Listing what one could approve is a read: the role decides it,
		// whatever credential the run has. Approving is a person's
		// act and asks authz.RequireOrgAdmin (canApproveOrg).
		if authz.RequireOrgAdminRole(ctx, g.Actor, org) == nil {
			g.AdminOrgs = append(g.AdminOrgs, org)
			if !slices.Contains(g.Orgs, org) {
				g.Orgs = append(g.Orgs, org)
			}
		}
	}
	return nil
}

// fanoutGrant adds the repo fan-out and each project's sharing switch.
func (s *service) fanoutGrant(ctx context.Context, g *memscope.Grant, projects []*core.Project) error {
	if len(projects) == 0 {
		return nil
	}
	keys, err := store.ListMemoryRepoKeysOfProjects(ctx, s.deps.DB, g.Projects)
	if err != nil {
		return err
	}
	for _, p := range projects {
		if p.RemoteKey != nil && *p.RemoteKey != "" && !slices.Contains(keys, *p.RemoteKey) {
			keys = append(keys, *p.RemoteKey)
		}
	}
	g.RepoKeys = keys
	all := slices.Clone(projects)
	if len(keys) > 0 {
		origins, err := store.ListMemoryOriginProjects(ctx, s.deps.DB, keys)
		if err != nil {
			return err
		}
		origins = slices.DeleteFunc(origins, func(id string) bool { return slices.Contains(g.Projects, id) })
		// A repo key is never a side door: the origin project must itself be
		// readable.
		readable, err := s.readableProjects(ctx, g.Actor, origins)
		if err != nil {
			return err
		}
		g.FanoutProjects = projectIDs(readable)
		all = append(all, readable...)
	}
	for _, p := range all {
		share := true
		if p.OrgID != nil && *p.OrgID != "" {
			if share, err = s.shareLearned(ctx, *p.OrgID); err != nil {
				return err
			}
		}
		if share {
			g.ShareProjects = append(g.ShareProjects, p.ID)
		}
	}
	return nil
}

// shareLearned is orgID's "Share learned project facts with the team",
// cached ShareSettingCacheTTL per process. An error is never cached.
func (s *service) shareLearned(ctx context.Context, orgID string) (bool, error) {
	now := s.now()
	s.shares.mu.Lock()
	a, ok := s.shares.answers[orgID]
	s.shares.mu.Unlock()
	if ok && now.Before(a.expires) {
		return a.share, nil
	}
	share, err := store.MemoryShareLearnedFacts(ctx, s.deps.DB, orgID)
	if err != nil {
		return false, err
	}
	s.shares.mu.Lock()
	s.shares.answers[orgID] = shareAnswer{share: share, expires: now.Add(ShareSettingCacheTTL)}
	s.shares.mu.Unlock()
	return share, nil
}
