// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	forgecli "github.com/reliant-labs/forge/cli"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/toolexec/transport"
)

// refusingProjectService refuses every caller as below the server's floor.
type refusingProjectService struct {
	reliantv1connect.UnimplementedProjectServiceHandler
	refusal *connect.Error
}

func (f *refusingProjectService) ListProjects(context.Context, *connect.Request[reliantv1.ListProjectsRequest]) (*connect.Response[reliantv1.ListProjectsResponse], error) {
	return nil, f.refusal
}

// TestUpgradeRefusalSurvivesTheWire: a real command against a server that
// refuses its version ends with the upgrade line and exit status, the detail
// and reason having crossed the Connect wire.
func TestUpgradeRefusalSurvivesTheWire(t *testing.T) {
	// The refusal as the frozen contract shapes it.
	refusal := connect.NewError(connect.CodeFailedPrecondition, errors.New("upgrade required"))
	detail, err := connect.NewErrorDetail(&errdetails.ErrorInfo{
		Reason: "UPGRADE_REQUIRED", Domain: "reliantlabs.io", Metadata: map[string]string{
			"client_kind": "cli", "client_version": "1.2.0", "min_version": "1.9.0",
			"upgrade_command": "brew upgrade --cask reliant",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	refusal.AddDetail(detail)
	refusal.Meta().Set(svcerr.ReasonHeader, errreason.UpgradeRequired)
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewProjectServiceHandler(&refusingProjectService{refusal: refusal}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	isolateCLI(t)
	// The loopback handler does not authenticate; use a non-token placeholder.
	loginFor(t, srv.URL, "test-only-upgrade-refusal")

	root := NewRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"project", "list", "--server", srv.URL})
	err = root.Execute()
	if err == nil {
		t.Fatal("expected the server's refusal")
	}
	got := cliconn.CLIError(err)
	const want = "reliant 1.2.0 is older than the minimum this server supports (1.9.0). Upgrade: brew upgrade --cask reliant"
	if got.Error() != want {
		t.Errorf("rendered:\n  %s\nwant:\n  %s", got, want)
	}
	if code := forgecli.ExitCode(got); code != 10 {
		t.Errorf("exit code = %d, want 10", code)
	}
}

// TestEveryServerClientSendsReliantClient keeps every reliant.v1 call the CLI
// makes identified: a server may refuse a request with no Reliant-Client
// header. An HTTP client to a Reliant server is built by
// cliconn.Connection.HTTPClientWithBearer (bearerAuthTransport) or, for the daemon
// gateway, transport.NewDaemonHTTPClient; both set the header on every unary
// and streaming request. A hand-built client here would not.
func TestEveryServerClientSendsReliantClient(t *testing.T) {
	forbidden := []string{"&http.Client{", "http.DefaultClient", "observe.NewHTTPClient(", "connect.NewClient["}
	for _, dir := range commandDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("reading package dir: %v", err)
		}
		for _, e := range entries {
			name := filepath.Join(dir, e.Name())
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == connectionFile {
				continue
			}
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatalf("reading %s: %v", name, err)
			}
			for _, bad := range forbidden {
				if bytes.Contains(src, []byte(bad)) {
					t.Errorf("%s builds its own HTTP client (%s), which sends no %s header — use conn.HTTPClient / HTTPClientWithBearer, or transport.NewDaemonHTTPClient for the gateway",
						name, bad, transport.ReliantClientHeader)
				}
			}
		}
	}
}
