package light_tool

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitremote"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

// connectionsTimeout bounds asking which apps are connected: for GitHub on a
// hosted deployment that is a control-plane round trip, and a slow one must
// cost the list its app tools, not the list.
const connectionsTimeout = 4 * time.Second

// maxForgeApps bounds the app names put in a description.
const maxForgeApps = 12

// integrationReliantCloud is the integration whose organization policy governs
// reading Reliant Cloud, as it does an agent's and a workflow's reads.
const integrationReliantCloud = "reliant_cloud"

// scope is the caller's own chat, and what the tools are fitted to in it.
type scope struct {
	userID string
	// chatID and thread are "" for a chat that does not exist yet
	// (openProjectScope).
	chatID    string
	thread    string
	projectID string
	project   string
	// daemonID is the machine the chat is pinned to, "" for none.
	daemonID string
	orgID    string // "" for a chat of no organization
	// shared is true while anyone but the owner can see the chat. A call's
	// transcript is saved in its chat, so the personal tools are off there.
	shared bool
	// audienceUnknown is set with shared when who sees the chat could not be
	// read: it is then treated as shared, but not said to be.
	audienceUnknown bool
	// general is a general conversation: its project only backs it, so it has
	// no files, no repository and no machine, and its own agent does the work
	// (generalChatTools in the workflow runtime says with what).
	general bool
	// repository is the project's GitHub repository, owner/name, or "".
	repository string
	// forgeApp is the chat's project's forge app; forgeApps every one the
	// person has in the chat's organization, forgeApp first.
	forgeApp  string
	forgeApps []string
}

// openScope reads the caller's own chat. NOT_FOUND for any other.
func (s *Service) openScope(ctx context.Context, userID, chatID string) (scope, error) {
	if chatID == "" {
		return scope{}, svcerr.InvalidArgument("chat_id is required")
	}
	chat, err := s.deps.Chats.GetChatRowWithUserCheck(ctx, chatID, userID)
	if err != nil {
		return scope{}, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	sc := scope{userID: userID, chatID: chat.ID, thread: chat.MainThreadID(), projectID: chat.ProjectID}
	if chat.OrgID != nil {
		sc.orgID = *chat.OrgID
	}
	if chat.ActiveDaemonID != nil {
		sc.daemonID = *chat.ActiveDaemonID
	}
	if sc.thread == "" {
		return scope{}, svcerr.FailedPrecondition("the chat has not started: start it before using its tools")
	}
	sc.shared, sc.audienceUnknown = s.seenByOthers(ctx, sc.chatID)
	project, err := s.deps.Rows.GetProject(ctx, chat.ProjectID)
	if err != nil {
		return scope{}, svcerr.WrapOr(err, svcerr.Internal("failed to get the chat's project"))
	}
	s.fitToProject(ctx, &sc, project)
	return sc, nil
}

// openProjectScope is the scope a new chat of the caller's in the project
// would open. Who may start one and the organization it would be in are
// StartChat's rules (launch.Launcher, chat.newChatOrgs), and as it makes a
// chat its owner's alone, shared is false.
func (s *Service) openProjectScope(ctx context.Context, userID, projectID, requestedOrg string) (scope, error) {
	project, err := s.deps.Projects.GetProjectWithUserCheck(ctx, projectID, userID)
	if err != nil {
		return scope{}, svcerr.WrapOr(err, svcerr.Internal("failed to get the project"))
	}
	projectOrg := ""
	if project.OrgID != nil {
		projectOrg = *project.OrgID
	}
	requestedOrg = strings.TrimSpace(requestedOrg)
	if requestedOrg == "" {
		requestedOrg = projectOrg
	}
	org, err := s.deps.Orgs.ActingOrg(ctx, userID, requestedOrg)
	if err != nil {
		return scope{}, err
	}
	if projectOrg != "" {
		if requestedOrg != projectOrg {
			return scope{}, svcerr.FailedPrecondition("the project belongs to another organization")
		}
		org = projectOrg
	}
	sc := scope{userID: userID, projectID: project.ID, orgID: org}
	s.fitToProject(ctx, &sc, project)
	return sc, nil
}

// fitToProject fills in what the tools' words say of the chat's project.
func (s *Service) fitToProject(ctx context.Context, sc *scope, project *core.Project) {
	sc.project = project.Name
	sc.general = project.SystemGeneralChat
	sc.repository = githubRepository(project)
	if s.deps.Forge != nil {
		s.readForgeApps(ctx, sc, project)
	}
}

// seenByOthers reports whether anyone but its owner can see the chat now. It
// fails closed: when that cannot be read it is true, and so is unknown.
func (s *Service) seenByOthers(ctx context.Context, chatID string) (seenByOthers, unknown bool) {
	seen, err := s.deps.ChatAudience.GetMemoryChatContext(ctx, chatID)
	if err != nil || seen == nil {
		s.deps.Logger.WarnContext(ctx, "light tools: could not read who sees the chat; its personal tools are off",
			"chat_id", chatID, "error", err)
		return true, true
	}
	return !seen.SeenOnlyByOwner, false
}

// readForgeApps fills the forge apps the chat's tools name. A failed read
// leaves them out: it costs the list its Reliant Cloud tools, not the list.
func (s *Service) readForgeApps(ctx context.Context, sc *scope, project *core.Project) {
	add := func(name string) {
		if forgeAppName.MatchString(name) && !slices.Contains(sc.forgeApps, name) {
			sc.forgeApps = append(sc.forgeApps, name)
		}
	}
	// The chat's tools default to the first: the forge name, then the apps
	// the project's repositories record, then those linked to it. The first
	// stays what callers hear today (projectfacts.ProjectApps picks none of
	// several).
	if project.ForgeProjectName != nil {
		add(*project.ForgeProjectName)
	}
	nested, err := s.deps.Rows.ListRepoForgeAppsByProject(ctx, project.ID)
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "light tools: reading the project's forge apps failed", "chat_id", sc.chatID, "error", err)
	}
	for _, app := range nested {
		add(app.Name)
	}
	links, err := s.deps.Rows.ListProjectHostedAppLinks(ctx, []string{project.ID})
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "light tools: reading the project's linked apps failed", "chat_id", sc.chatID, "error", err)
	}
	for _, link := range links {
		add(link.AppName)
	}
	if len(sc.forgeApps) > 0 {
		sc.forgeApp = sc.forgeApps[0]
	}
	filters := core.ProjectFilters{UserID: sc.userID, All: true}
	if sc.orgID != "" {
		filters.Org = &core.OrgScope{OrgID: sc.orgID}
	}
	projects, err := s.deps.Rows.ListProjects(ctx, filters)
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "light tools: listing the person's forge apps failed", "chat_id", sc.chatID, "error", err)
	}
	var others []string
	for _, p := range projects {
		if p.ForgeProjectName != nil {
			others = append(others, *p.ForgeProjectName)
		}
	}
	sort.Strings(others)
	for _, name := range others {
		if len(sc.forgeApps) >= maxForgeApps {
			break
		}
		add(name)
	}
}

// Names that go into a tool's description come from files and remotes, so
// only the characters such a name has are let through.
var (
	forgeAppName     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	githubRepoFormat = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
)

func githubRepository(project *core.Project) string {
	if project.RemoteURL == nil {
		return ""
	}
	repo, ok := strings.CutPrefix(gitremote.Canonical(*project.RemoteURL), "github.com/")
	if !ok || !githubRepoFormat.MatchString(repo) {
		return ""
	}
	return repo
}

// excludesMemory reports whether the chat's agent works without Reliant's
// memory, by the rule its next turn follows. What is spoken is attached to that
// agent's next message, so a memory read aloud would reach it: the memory
// tools are withheld from the call too. It fails closed. A chat that does not
// exist yet is taken to use it.
func (s *Service) excludesMemory(ctx context.Context, sc scope) bool {
	if sc.chatID == "" {
		return false
	}
	excluded, err := s.deps.AmbientMemory.ThreadExcludesAmbientMemory(ctx, sc.chatID, sc.thread)
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "light tools: could not read whether the chat excludes memory; its memory tools are not offered",
			"chat_id", sc.chatID, "error", err)
		return true
	}
	return excluded
}

// access says whether each app's tools are offered in sc now
// (httpaction.AccessUsable: connected, or for Reliant Cloud readable, and
// allowed by the organization's policy), and if not, why. "" is Reliant's own.
// It fails closed: an app that could not be judged is AccessUnknown.
func (s *Service) access(ctx context.Context, sc scope) map[string]httpaction.Access {
	out := map[string]httpaction.Access{"": httpaction.AccessUsable}
	askCtx, cancel := context.WithTimeout(ctx, connectionsTimeout)
	defer cancel()
	asked := slices.DeleteFunc(slices.Clone(connectedApps), func(app string) bool { return sc.shared && personalApps[app] })
	var access map[string]httpaction.Access
	var err error
	if sc.chatID == "" {
		access, err = s.deps.Connections.IntegrationAccessBy(askCtx, sc.userID, sc.orgID, asked)
	} else {
		access, err = s.deps.Connections.IntegrationAccess(askCtx, sc.chatID, sc.thread, asked)
	}
	for _, app := range asked {
		out[app] = access[app]
		if out[app] == httpaction.AccessUnknown {
			s.deps.Logger.WarnContext(ctx, "light tools: could not tell whether an app is connected; its tools are not offered",
				"chat_id", sc.chatID, "app", app, "error", err)
		}
	}
	if s.deps.Forge != nil && len(sc.forgeApps) > 0 {
		if d, err := orgpolicy.JudgeIntegration(ctx, sc.orgID, integrationReliantCloud, true); err == nil && !d.Refused {
			out[appForge] = httpaction.AccessUsable
		}
	}
	return out
}
