package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/cloudcred"
	"github.com/reliant-labs/forge/pkg/credentials"
)

// storeOtherAccount leaves a live `forge login` for another account on this
// machine, and returns the credentials file.
func storeOtherAccount(t *testing.T, endpoint string) string {
	t.Helper()
	path, err := cloud.CredentialsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := credentials.Store(path, endpoint, cloud.HumanClientID,
		credentials.Credential{Kind: cloud.KindHuman, Token: "rlat_another_account", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return path
}

// A stored login for an account outside the project's org used to outrank the
// host's sign-in, so every command failed "hosted project not found" although
// the host's account could see the project.
func TestUnderAHostOnlyTheHostsTokenIsSent(t *testing.T) {
	var mu sync.Mutex
	var bearers []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		bearers = append(bearers, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/") {
		case cloud.ProcGetOrganization:
			_, _ = w.Write([]byte(orgReplyJSON()))
		case procEnvs:
			_, _ = w.Write([]byte(`{"environments":[{"id":"env-prod","name":"prod","project":"obstarget"}]}`))
		default:
			_, _ = w.Write([]byte(`{"issues":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	obsTargetProject(t, srv.URL)
	withProjectName(t, "obstarget")
	t.Setenv(cloud.DefaultTokenEnv, "")
	t.Setenv("FORGE_HOME", t.TempDir())
	useFakeCredentialHelper(t, "rlat_from_the_host")
	storeOtherAccount(t, srv.URL)

	if _, err := runObsIssuesCloud(t); err != nil {
		t.Fatalf("obs issues: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bearers) == 0 || slices.ContainsFunc(bearers, func(b string) bool { return b != "rlat_from_the_host" }) {
		t.Errorf("sent %v, want only the host's token", bearers)
	}
}

func TestForgeLoginIsRefusedUnderAHost(t *testing.T) {
	t.Setenv("FORGE_HOME", t.TempDir())
	useFakeCredentialHelper(t, "rlat_from_the_host")
	prev := openLoginBrowser
	openLoginBrowser = func(string) error {
		t.Error("a browser was opened")
		return nil
	}
	t.Cleanup(func() { openLoginBrowser = prev })
	path, err := cloud.CredentialsPath()
	if err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"login", "--endpoint", "https://cp.example.test"},
		{"login", "--endpoint", "https://cp.example.test", "--token", "rlat_pasted"},
		{"login", "--endpoint", "https://cp.example.test", "--token", "rlat_pasted", "--no-verify"},
	} {
		out, err := runLoginCmd(t, args...)
		if err == nil {
			t.Fatalf("%v succeeded:\n%s", args, out)
		}
		for _, want := range []string{"already signed in through your host application (Reliant)", "nothing was stored", "--token", cloud.DefaultTokenEnv} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v: error lacks %q:\n%v", args, want, err)
			}
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the credentials file was written (stat err %v)", err)
	}
}

// An old stored login can still be revoked from a machine now under a host.
func TestForgeLogoutWorksUnderAHost(t *testing.T) {
	var revoked []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		revoked = append(revoked, r.URL.Path+" "+r.Header.Get("Authorization"))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FORGE_HOME", t.TempDir())
	useFakeCredentialHelper(t, "rlat_from_the_host")
	path := storeOtherAccount(t, srv.URL)

	out, err := runLoginCmd(t, "logout", "--endpoint", srv.URL)
	if err != nil || !strings.Contains(out, "Logged out of") {
		t.Fatalf("logout: %v\n%s", err, out)
	}
	if !slices.Equal(revoked, []string{"/oauth/revoke Bearer rlat_another_account"}) {
		t.Errorf("revoked %v, want the stored login", revoked)
	}
	if _, err := credentials.Lookup(path, srv.URL, cloud.HumanClientID); err == nil {
		t.Error("the stored login is still there")
	}
}

// `cloud status` is where a stored login that a host shadows is mentioned.
func TestCloudStatusSaysAStoredLoginIsNotUsedUnderAHost(t *testing.T) {
	const url = "https://cp.example.test"
	obsTargetProject(t, url)
	t.Setenv("FORGE_KCL_RENDER_FIXTURE", writeKCLFixture(t, `{"output":{"control_plane":{"type":"control_plane","endpoint":"`+url+`"}}}`))
	t.Setenv(cloud.DefaultTokenEnv, "")
	t.Setenv("FORGE_HOME", t.TempDir())
	useFakeCredentialHelper(t, "rlat_from_the_host")
	status := func() string {
		t.Helper()
		cmd := newCloudCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"status", "prod"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("cloud status: %v\n%s", err, out.String())
		}
		return out.String()
	}

	if out := status(); !strings.Contains(out, "(credential helper)") || strings.Contains(out, "note:") {
		t.Errorf("with nothing stored:\n%s", out)
	}
	path := storeOtherAccount(t, url)
	out := status()
	for _, want := range []string{
		"(credential helper)",
		"the forge login stored in " + path + " is not used under your host application",
		"logout --endpoint " + url + "` removes it",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	t.Setenv(cloudcred.HelperEnv, "")
	if out := status(); !strings.Contains(out, "(credentials file)") || strings.Contains(out, "note:") {
		t.Errorf("standalone:\n%s", out)
	}
}
