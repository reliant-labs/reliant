package cli

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/internal/deployredact"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// claimRedactionToken is a claim token of the real shape (rcl_ + 43
// base64url characters), so the shape matchers are what is tested.
const claimRedactionToken = "rcl_Zk3pQ8vN1xT7bW2mR9cY4hL6sD0fJ5gA_uE-oIqKwXz"

// recordingCP answers the deploy-attempt rpcs (the claimable fake does not)
// and keeps every request body the deploy sent.
type recordingCP struct {
	next http.Handler
	mu   sync.Mutex
	sent map[string][]string
}

func (c *recordingCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.sent[r.URL.Path] = append(c.sent[r.URL.Path], string(body))
	c.mu.Unlock()
	switch r.URL.Path {
	case "/" + procOpenDeployAttempt, "/" + procReportDeployAttempt, "/" + procCloseDeployAttempt:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	c.next.ServeHTTP(w, r)
}

// A claimable deploy shows its claim link to the person who ran it — the
// terminal, and the --json document on stdout — and nowhere else: no file
// the deploy writes, outside the credential store `env status --claimable`
// reads it back from, and no request it sends to the control plane. The
// attempt record (its log and its report_json) carries the redacted form.
func TestClaimableDeploy_ClaimLinkIsNeverPersistedOrUploaded(t *testing.T) {
	testkit.Slow(t, "scaffolds a site project and runs the whole claimable deploy")
	requirePOSIXFake(t, "docker")
	for _, mode := range []struct {
		name string
		args []string
	}{
		{"text", nil},
		{"json", []string{"--json"}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			fake, _ := claimableFixture(t)
			fake.claimURL = "https://app.reliant.dev/claim#" + claimRedactionToken
			cp := &recordingCP{next: fake, sent: map[string][]string{}}
			srv := httptest.NewServer(cp)
			t.Cleanup(srv.Close)
			redirectHTTPTo(t, srv)

			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\ncat >/dev/null 2>&1 || true\necho 'Login Succeeded'\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			home, tmp := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("TMPDIR", tmp)
			os.Unsetenv("DOCKER_CONFIG")

			dir := filepath.Join(t.TempDir(), "my-landing")
			writeAdoptFixture(t, dir, map[string]string{
				"package.json": `{"name":"landing","private":true,"scripts":{"build":"vite build"},"devDependencies":{"vite":"^5.0.0"}}`,
				"index.html":   "<h1>hi</h1>\n", ".gitignore": "node_modules\n",
			})
			t.Chdir(dir)
			t.Setenv("FORGE_SKIP_NPM_INSTALL", "1")
			fake.project, fake.env = "my-landing", "prod"

			var runErr error
			stdout, stderr := captureStdoutAndStderr(t, func() {
				cmd := newTestRootCmd(t)
				cmd.SetArgs(append([]string{"env", "deploy", "prod", "--claimable", "--no-wait"}, mode.args...))
				runErr = cmd.ExecuteContext(context.Background())
			})
			if runErr != nil {
				t.Fatalf("deploy: %v\nstdout:\n%s\nstderr:\n%s\ndeploy failed: %v", runErr, stdout, stderr, runErr)
			}
			// The person who ran it is shown the link.
			if !strings.Contains(stdout+stderr, claimRedactionToken) {
				t.Fatalf("the claim link was not shown to the user:\n%s\n%s", stdout, stderr)
			}

			// No request carried it, and the attempt record got the redacted
			// form instead: the control plane did hear about this deploy.
			cp.mu.Lock()
			defer cp.mu.Unlock()
			for path, bodies := range cp.sent {
				for _, b := range bodies {
					if strings.Contains(b, claimRedactionToken) || strings.Contains(b, "claim#rcl_") {
						t.Errorf("request %s carried the claim token:\n%s", path, b)
					}
				}
			}
			if len(cp.sent["/"+procCloseDeployAttempt]) == 0 {
				t.Fatal("the attempt was never closed: the test did not exercise the attempt record")
			}
			attempt := strings.Join(cp.sent["/"+procReportDeployAttempt], "") + strings.Join(cp.sent["/"+procCloseDeployAttempt], "")
			// (JSON-encoded, "<redacted>" reads "\u003credacted\u003e".)
			if !strings.Contains(attempt, strings.TrimSuffix(deployredact.ClaimLink, "<redacted>")) {
				t.Errorf("the attempt record does not carry the redacted claim link; sent:\n%s", attempt)
			}

			// No file holds it, but the credential store.
			credentials := filepath.Join(os.Getenv("FORGE_HOME"), "credentials.json")
			for _, root := range []string{dir, home, tmp, os.Getenv("FORGE_HOME")} {
				_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() {
						return nil
					}
					b, rerr := os.ReadFile(path)
					if rerr != nil || !bytes.Contains(b, []byte(claimRedactionToken)) {
						return nil
					}
					if filepath.Base(path) == filepath.Base(credentials) {
						return nil // the credential store, beside the access token
					}
					t.Errorf("%s holds the claim token", path)
					return nil
				})
			}
		})
	}
}
