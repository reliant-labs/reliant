package httpaction

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

// repoWriteManifest is a github manifest with one repository content write
// (content.put, as the catalog's) and one read beside it.
const repoWriteManifest = `
id: github
version: 1
display_name: GitHub
connection:
  base_url: "https://api.example.com"
  auth:
    - api_key: { in: header, name: X-Key }
actions:
  - id: content.put
    placement: server
    mutates: true
    params:
      type: object
      properties: { owner: { type: string }, repo: { type: string }, path: { type: string } }
    request:
      method: PUT
      path: "/repos/{{ params.owner }}/{{ params.repo }}/contents/{{ params.path }}"
  - id: repo.get
    placement: server
    params:
      type: object
      properties: { owner: { type: string }, repo: { type: string } }
    request:
      method: GET
      path: "/repos/{{ params.owner }}/{{ params.repo }}"
`

// scopedCred is the App's installation token for one repository.
type scopedCred struct {
	fakeCred
	owner, repo string
}

func (c scopedCred) ScopedRepository() (string, string) { return c.owner, c.repo }

// activationSource is a credential source that also reports the repository
// the run's activation is bound to.
type activationSource struct {
	fixedSource
	bound string
	err   error
}

func (s *activationSource) ActivationRepositoryOf(_ context.Context, runID string) (string, error) {
	if runID != "run-1" {
		return "", errors.New("unknown run")
	}
	return s.bound, s.err
}

// A server-side repository content write (owner decision c669496f,
// 2026-12-15) is sent only from a workflow's action step, in a run acting as
// the App, to the activation's repository, with the App's token for exactly
// that repository. Every other shape is refused before anything is sent.
func TestRepoContentWriteIsHeldToTheActivationsRepository(t *testing.T) {
	var sent atomic.Int32
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	m, err := manifest.Parse([]byte(repoWriteManifest), manifest.TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	put, get := m.GetActions()[0], m.GetActions()[1]
	token := scopedCred{fakeCred: fakeCred{id: "controlplane:github-app", secret: "inst-token"}, owner: "acme", repo: "site"}
	params := func() map[string]any {
		return map[string]any{"owner": "acme", "repo": "site", "path": "content/blog/a.md"}
	}
	site := CallSite{RunID: "run-1", WorkflowStep: true, ActingIdentity: IdentityApp}

	for _, tc := range []struct {
		name   string
		action *reliantv1.ActionSpec
		params map[string]any
		src    CredentialSource
		site   func(CallSite) CallSite
		// code is the refusal's; "" is sent.
		code string
	}{
		{name: "the allowed write", src: &activationSource{fixedSource: fixedSource{cred: token}, bound: "acme/site"}},
		{name: "repository names compare without case", src: &activationSource{fixedSource: fixedSource{cred: token}, bound: "Acme/Site"}},
		{name: "an agent's tool, not a workflow step", src: &activationSource{fixedSource: fixedSource{cred: token}, bound: "acme/site"},
			site: func(s CallSite) CallSite { s.WorkflowStep = false; return s }, code: CodeFailedPrecondition},
		{name: "a run acting as its owner", src: &activationSource{fixedSource: fixedSource{cred: token}, bound: "acme/site"},
			site: func(s CallSite) CallSite { s.ActingIdentity = ""; return s }, code: CodeFailedPrecondition},
		{name: "a step's own declared secret", src: &activationSource{fixedSource: fixedSource{cred: token}, bound: "acme/site"},
			site: func(s CallSite) CallSite { s.StepCredential = fakeCred{id: "secret", secret: "pat"}; return s }, code: CodeFailedPrecondition},
		{name: "another repository than the activation's", src: &activationSource{fixedSource: fixedSource{cred: token}, bound: "acme/other"},
			code: CodeFailedPrecondition},
		{name: "an activation bound to no repository", src: &activationSource{fixedSource: fixedSource{cred: token}},
			code: CodeFailedPrecondition},
		{name: "a source that cannot tell the activation's repository", src: &fixedSource{cred: token},
			code: CodeFailedPrecondition},
		{name: "the activation's repository cannot be read", src: &activationSource{fixedSource: fixedSource{cred: token}, err: errors.New("db down")},
			code: CodeUnavailable},
		{name: "no repository named", params: map[string]any{"path": "a.md"}, src: &activationSource{fixedSource: fixedSource{cred: token}, bound: "acme/site"},
			code: CodeFailedPrecondition},
		{name: "a saved connection or the owner's token", src: &activationSource{fixedSource: fixedSource{cred: token.fakeCred}, bound: "acme/site"},
			code: CodeFailedPrecondition},
		{name: "the App's token for another repository", src: &activationSource{fixedSource: fixedSource{cred: scopedCred{fakeCred: token.fakeCred, owner: "acme", repo: "other"}}, bound: "acme/site"},
			code: CodeFailedPrecondition},
		// A read is not a repository content write: nothing here applies.
		{name: "a read beside it", action: get, src: &fixedSource{cred: token.fakeCred},
			site: func(CallSite) CallSite { return CallSite{RunID: "run-1"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent.Store(0)
			action := tc.action
			if action == nil {
				action = put
			}
			p := tc.params
			if p == nil {
				p = params()
			}
			s := site
			if tc.site != nil {
				s = tc.site(site)
			}
			res, err := tenantRunner(t, srv).RunAuthenticated(context.Background(), m, action, p, tc.src, s)
			if tc.code == "" {
				if err != nil || res.IsError {
					t.Fatalf("want sent, got %v %+v", err, res)
				}
				if sent.Load() != 1 {
					t.Fatalf("requests sent: %d, want 1", sent.Load())
				}
				return
			}
			var ce *CredentialError
			if !errors.As(err, &ce) || ce.Code != tc.code {
				t.Fatalf("want a %s refusal, got %v", tc.code, err)
			}
			if sent.Load() != 0 {
				t.Fatalf("a refused write sent %d request(s)", sent.Load())
			}
		})
	}
}

// The refusal says what the rule is, so a workflow author can fix the run.
func TestRepoContentWriteRefusalNamesTheRule(t *testing.T) {
	m, err := manifest.Parse([]byte(repoWriteManifest), manifest.TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	src := &activationSource{bound: "acme/site"}
	_, err = newRunner().RunAuthenticated(context.Background(), m, m.GetActions()[0],
		map[string]any{"owner": "acme", "repo": "site", "path": "a.md"}, src, CallSite{RunID: "run-1", WorkflowStep: true})
	if err == nil || !strings.Contains(err.Error(), "--acting-as app") {
		t.Fatalf("refusal: %v", err)
	}
	if len(src.got) != 0 {
		t.Fatalf("a refused write asked for a credential: %+v", src.got)
	}
}

func TestRepoContentWriteRefusesExecutableGitHubConfiguration(t *testing.T) {
	m, err := manifest.Parse([]byte(repoWriteManifest), manifest.TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{
		".github/workflows/ci.yml", ".github/workflows/nested/ci.yml",
		".github/actions/deploy/action.yml", ".github/actions/deploy/run.sh",
		".GitHub/Workflows/ci.yml", ".GITHUB/ACTIONS/deploy/action.yml",
		".github/workflows", ".github/actions",
	} {
		t.Run(file, func(t *testing.T) {
			src := &activationSource{bound: "acme/site"}
			_, err := newRunner().RunAuthenticated(context.Background(), m, m.GetActions()[0],
				map[string]any{"owner": "acme", "repo": "site", "path": file}, src,
				CallSite{RunID: "run-1", WorkflowStep: true, ActingIdentity: IdentityApp})
			var ce *CredentialError
			if !errors.As(err, &ce) || ce.Code != CodeFailedPrecondition || !strings.Contains(ce.Message, ".github/actions/**") {
				t.Fatalf("want executable configuration refusal, got %v", err)
			}
			if len(src.got) != 0 {
				t.Fatal("a forbidden write asked for a credential")
			}
		})
	}
}

func TestRepoContentWriteActions(t *testing.T) {
	got := RepoContentWriteActions()
	if strings.Join(got, ",") != "github/content.put,github/ref.create" {
		t.Fatalf("RepoContentWriteActions = %v", got)
	}
	if !RepoContentWrite("github", "ref.create") || RepoContentWrite("github", "repo.get_content") || RepoContentWrite("gitea", "content.put") {
		t.Fatal("RepoContentWrite misclassifies")
	}
}

func TestValidRepositoryName(t *testing.T) {
	for s, want := range map[string]bool{
		"acme/site": true, "a-b/c.d_e": true,
		"": false, "acme": false, "acme/": false, "/site": false, "acme/site/x": false, "acme/..": false, "acme/.": false, "-acme/site": false,
	} {
		if ValidRepositoryName(s) != want {
			t.Errorf("ValidRepositoryName(%q) = %v", s, !want)
		}
	}
}
