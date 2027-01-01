package cli

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/bugreport"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/cloudcred"
	"github.com/reliant-labs/forge/pkg/credentials"
)

// A report goes to one control plane, whatever the project deploys to, so it
// carries only a sign-in for THAT one. The token in the environment is the
// project's and names no control plane: it never leaves with a report.
func TestReportBugSendsOnlyASignInForItsOwnControlPlane(t *testing.T) {
	const projectToken = "rlat_ANOTHERPLANE"
	for _, tc := range []struct {
		name      string
		loginFor  string // "" stores none, "own" is the control plane reported to
		anonymous bool
		want      string
	}{
		{name: "only a token in the environment", want: ""},
		{name: "signed in to another control plane", loginFor: "https://cp.example", want: ""},
		{name: "signed in", loginFor: "own", want: "Bearer rlat_LOGIN"},
		{name: "signed in, anonymous", loginFor: "own", anonymous: true, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = append(got, r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte("{}"))
			}))
			defer srv.Close()

			home := t.TempDir()
			t.Setenv("FORGE_HOME", home)
			t.Setenv(cloudcred.HelperEnv, "")
			t.Setenv(cloud.DefaultTokenEnv, projectToken)
			t.Setenv(bugreport.EndpointEnv, srv.URL)
			if tc.loginFor != "" {
				endpoint := tc.loginFor
				if endpoint == "own" {
					endpoint = srv.URL
				}
				storeReportBugLogin(t, filepath.Join(home, "credentials.json"), endpoint)
			}

			args := []string{"--severity", "low", "--title", "a defect", "--actual", "it fails"}
			if tc.anonymous {
				args = append(args, "--anonymous")
			}
			cmd := newReportBugCmd()
			cmd.SetArgs(args)
			cmd.SetOut(t.Output())
			cmd.SetErr(t.Output())
			if err := cmd.Execute(); err != nil {
				t.Fatalf("the report must be filed whatever the credential: %v", err)
			}
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("Authorization of each request = %q, want one %q", got, tc.want)
			}
		})
	}
}

func storeReportBugLogin(t *testing.T, path, endpoint string) {
	t.Helper()
	if err := credentials.Store(path, endpoint, cloud.HumanClientID, credentials.Credential{Kind: cloud.KindHuman, Token: "rlat_LOGIN", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}
