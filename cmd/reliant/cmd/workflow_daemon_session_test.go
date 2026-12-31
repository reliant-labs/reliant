// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

// With both a daemon session and a stored login for the server, the flag
// decides which bearer every request of status and terminate carries.
func TestWorkflowStatusAndTerminateDaemonSession(t *testing.T) {
	const daemon, login = "rlat_synthetic_daemon_session", "rlat_synthetic_stored_login"
	for _, verb := range []string{"status", "terminate"} {
		for _, tc := range []struct {
			name  string
			flags []string
			want  string
		}{
			{name: "daemon session", flags: []string{"--daemon-session"}, want: daemon},
			{name: "stored login", want: login},
		} {
			t.Run(verb+"/"+tc.name, func(t *testing.T) {
				h := newSuperviseHarness(t)
				h.chat.root = &reliantv1.WorkflowExecution{Id: "chat-1", State: reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE}

				var mu sync.Mutex
				var sent []string
				recorder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					sent = append(sent, r.Header.Get("Authorization"))
					mu.Unlock()
					h.server.Config.Handler.ServeHTTP(w, r)
				}))
				t.Cleanup(recorder.Close)
				t.Setenv(cliconn.EnvServerURL, recorder.URL)
				loginFor(t, recorder.URL, login)
				expiry := time.Now().Add(time.Hour)
				if err := auth.WriteDaemonCredentials(&auth.DaemonCredentials{ServerURL: recorder.URL, Sub: "owner", PAT: daemon, ExpiresAt: &expiry}); err != nil {
					t.Fatal(err)
				}

				if _, _, err := h.run(t, "", append([]string{"workflow", verb, "chat-1"}, tc.flags...)...); err != nil {
					t.Fatalf("%s failed: %v", verb, err)
				}

				mu.Lock()
				defer mu.Unlock()
				if len(sent) == 0 || slices.ContainsFunc(sent, func(got string) bool { return got != "Bearer "+tc.want }) {
					t.Fatalf("Authorization headers = %q, want every one to carry %q", sent, tc.want)
				}
			})
		}
	}
}
