package httpaction

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// Server-side repository writes.
//
// The server roles touch no repository contents: those are read and written
// on the user's daemons (owner, 2026-11-27; internal/architecture's
// TestServerRolesRunNoCode). Owner decision c669496f, 2026-12-15:
// server-side GitHub writes are allowed for workflows only, scoped to the
// repository of the workflow's activation, through the per-repository
// installation token the GitHub App mints for an activation that acts as the
// App (`reliant trigger activate --acting-as app`). Agent chats keep writing
// through their daemons.
//
// The actions below are those writes. The runner holds every call of one,
// before any credential is chosen and again before anything is sent, to all
// of:
//
//   - a workflow's own action step (CallSite.WorkflowStep): never an agent's
//     integration tool, a workflow check or a picker. The actions also have no
//     `tool:` block, so no agent is offered them at all;
//   - a run an activation launched acting as the App
//     (CallSite.ActingIdentity is IdentityApp, which only a launch stamps and
//     a person's own run never carries);
//   - the activation's repository: the call's owner/repo is the one
//     ActivationRepositorySource reports for the run, and nothing else;
//   - a credential minted for that one repository (RepositoryScoped): the
//     App's installation token, never the owner's token, a saved connection
//     or a step's declared secret.
//
// A new entry is the owner's decision, as the architecture guard's
// catalogContentsWriteAllowed is; a test holds the two equal.
var repoContentWrites = map[string]bool{
	"github/ref.create":  true,
	"github/content.put": true,
}

// RepoContentWrite reports whether integrationID/actionID writes a
// repository's contents from a server role (repoContentWrites).
func RepoContentWrite(integrationID, actionID string) bool {
	return repoContentWrites[integrationID+"/"+actionID]
}

// RepoContentWriteActions lists repoContentWrites as "<integration>/<action>",
// sorted.
func RepoContentWriteActions() []string {
	out := make([]string, 0, len(repoContentWrites))
	for id := range repoContentWrites {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// RepositoryScoped is a Credential that is good for exactly one repository:
// the GitHub App's installation token, minted for the repository the call
// names. A repository content write is sent only with one, for its target.
type RepositoryScoped interface {
	Credential
	// ScopedRepository is the repository the credential was minted for.
	ScopedRepository() (owner, repo string)
}

// ActivationRepositorySource is a CredentialSource that can say which
// repository the activation that launched a run is bound to (connauth's is
// one): "owner/name", or "" when the run has no activation or the activation
// names no repository.
type ActivationRepositorySource interface {
	ActivationRepositoryOf(ctx context.Context, runID string) (string, error)
}

// repositoryName is an owner/name pair GitHub accepts.
var repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// ValidRepositoryName reports whether s is "owner/name" with GitHub's
// characters, and neither part a dot segment.
func ValidRepositoryName(s string) bool {
	if !repositoryName.MatchString(s) {
		return false
	}
	name := s[strings.IndexByte(s, '/')+1:]
	return name != "." && name != ".."
}

// repoWriteRefused is the refusal of a repository content write: final,
// nothing was sent.
func repoWriteRefused(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, why string) error {
	return &CredentialError{Code: CodeFailedPrecondition,
		Message: fmt.Sprintf("%s/%s writes a repository's contents from the server, which only a workflow's own step may do, in a run its activation launched acting as the Reliant GitHub App, on the activation's repository: %s", m.GetId(), a.GetId(), why)}
}

// admitRepoContentWrite holds a repository content write to its caller, its
// run and its target before any credential is chosen. It returns the target,
// which the credential must then be scoped to (checkRepoScoped). A call that
// is not such a write is admitted untouched.
func admitRepoContentWrite(ctx context.Context, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any, src CredentialSource, site CallSite) (owner, repo string, write bool, err error) {
	if !RepoContentWrite(m.GetId(), a.GetId()) {
		return "", "", false, nil
	}
	refuse := func(why string) (string, string, bool, error) {
		return "", "", true, repoWriteRefused(m, a, why)
	}
	switch {
	case !site.WorkflowStep:
		return refuse("this call is not a workflow's action step")
	case site.ActingIdentity != IdentityApp:
		return refuse("this run does not act as the Reliant GitHub App (activate the workflow with --acting-as app)")
	case site.StepCredential != nil:
		return refuse("it is made with the App's token for the repository, never a step's own secret")
	}
	if a.GetId() == "content.put" {
		file, _ := params["path"].(string)
		// Workflow definitions and local/composite actions execute code with
		// repository secrets. Refuse them here before minting, independently
		// of GitHub's workflows permission (which does not protect actions).
		for _, dir := range []string{".github/workflows", ".github/actions"} {
			if strings.EqualFold(file, dir) || strings.HasPrefix(strings.ToLower(file), dir+"/") {
				return refuse("server-side content.put cannot write .github/workflows/** or .github/actions/**")
			}
		}
	}
	owner, _ = params["owner"].(string)
	repo, _ = params["repo"].(string)
	target := strings.TrimSpace(owner) + "/" + strings.TrimSpace(repo)
	if !ValidRepositoryName(target) {
		return refuse("it names no repository (owner and repo)")
	}
	activations, ok := src.(ActivationRepositorySource)
	if !ok || site.RunID == "" {
		return refuse("this process cannot tell which repository the run's activation is bound to")
	}
	bound, lerr := activations.ActivationRepositoryOf(ctx, site.RunID)
	if lerr != nil {
		return "", "", true, &CredentialError{Code: CodeUnavailable,
			Message: "could not read the repository this run's activation is bound to; try again", Err: lerr}
	}
	if bound == "" {
		return refuse("the run's activation is bound to no repository (its event names none, and it sets no repository input)")
	}
	if !strings.EqualFold(bound, target) {
		return refuse(fmt.Sprintf("it targets %s, and the run's activation is bound to %s", target, bound))
	}
	return strings.TrimSpace(owner), strings.TrimSpace(repo), true, nil
}

// checkRepoScoped holds a repository content write's credential to the App's
// installation token for its one target repository.
func checkRepoScoped(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, cred Credential, owner, repo string) error {
	scoped, ok := cred.(RepositoryScoped)
	if !ok {
		return repoWriteRefused(m, a, "the credential that resolved is not the App's installation token for the repository (a saved connection or the owner's own token cannot make this write)")
	}
	gotOwner, gotRepo := scoped.ScopedRepository()
	if !strings.EqualFold(gotOwner, owner) || !strings.EqualFold(gotRepo, repo) {
		return repoWriteRefused(m, a, fmt.Sprintf("the App's token was minted for %s/%s, not %s/%s", gotOwner, gotRepo, owner, repo))
	}
	return nil
}
