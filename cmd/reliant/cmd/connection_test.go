// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/toolexec/transport"
	"github.com/reliant-labs/reliant/internal/version"
)

// hostedServerURL is CLIConfig's proto default for --server: the hosted API.
const hostedServerURL = "https://api.reliantapi.com"

// resolveWithArgs runs the real root command with the given global flags and
// returns what a subcommand would resolve. Driving it through cobra (rather
// than calling the resolver with hand-built flags) is the point: it exercises
// the actual flag registration and the Changed bookkeeping precedence keys on.
// The probe sits under `auth`, one of CLIConfig's subtrees, as every
// server-facing command does.
func resolveWithArgs(t *testing.T, args ...string) (*cliconn.Connection, error) {
	t.Helper()

	var (
		got     *cliconn.Connection
		resErr  error
		probeIn = &cobra.Command{
			Use: "resolve-probe",
			RunE: func(cmd *cobra.Command, _ []string) error {
				got, resErr = cliconn.ResolveServer(cmd)
				return nil
			},
		}
	)

	root := NewRootCmd()
	authCmd, _, err := root.Find([]string{"auth"})
	if err != nil {
		t.Fatal(err)
	}
	authCmd.AddCommand(probeIn)
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(append([]string{"auth", "resolve-probe"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("probe command failed: %v", err)
	}
	return got, resErr
}

func TestResolveServerPrecedence(t *testing.T) {
	const flagServerV = "http://localhost:9999"

	t.Run("no flag, no env: the build's default", func(t *testing.T) {
		// The default is the HOSTED endpoint: a binary built from this repo
		// targets the hosted platform so `go install` works with no flags;
		// loopback is what you opt INTO. See proto/reliant/config/v1/cli_config.proto.
		isolateCLI(t)
		conn, err := resolveWithArgs(t)
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.ServerURL != hostedServerURL || conn.ServerSource != cliconn.SourceDefault {
			t.Errorf("got %q (%v), want the build's default", conn.ServerURL, conn.ServerSource)
		}
	})

	t.Run("RELIANT_SERVER_URL beats the default", func(t *testing.T) {
		isolateCLI(t)
		t.Setenv(cliconn.EnvServerURL, "http://localhost:8123")
		conn, err := resolveWithArgs(t)
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.ServerURL != "http://localhost:8123" || conn.ServerSource != cliconn.SourceEnv {
			t.Errorf("got %q (%v), want the env value", conn.ServerURL, conn.ServerSource)
		}
	})

	t.Run("--server beats RELIANT_SERVER_URL", func(t *testing.T) {
		isolateCLI(t)
		t.Setenv(cliconn.EnvServerURL, "http://localhost:8123")
		conn, err := resolveWithArgs(t, "--server", flagServerV)
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.ServerURL != flagServerV || conn.ServerSource != cliconn.SourceFlag {
			t.Errorf("got %q (%v), want the flag value", conn.ServerURL, conn.ServerSource)
		}
	})

	t.Run("an explicitly empty --server is not an unset flag", func(t *testing.T) {
		isolateCLI(t)
		conn, err := resolveWithArgs(t, "--server", "")
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.ServerURL != "" || conn.ServerSource != cliconn.SourceFlag {
			t.Errorf("got %q (%v), want the explicitly empty flag value", conn.ServerURL, conn.ServerSource)
		}
	})

	// The bug `reliant context` caused, pinned so no stored state returns: a
	// login stored for a dev server must not steer a prod-baked binary.
	t.Run("a stored login never chooses the server", func(t *testing.T) {
		isolateCLI(t)
		loginFor(t, "http://localhost:3091", "rlat_dev")
		conn, err := resolveWithArgs(t)
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.ServerURL != hostedServerURL {
			t.Errorf("ServerURL = %q; a stored login must never select the server", conn.ServerURL)
		}
	})
}

func TestResolveGatewayPrecedence(t *testing.T) {

	t.Run("explicit --gateway wins", func(t *testing.T) {
		isolateCLI(t)
		conn, err := resolveWithArgs(t, "--gateway", "https://gw.example.com")
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.GatewayURL != "https://gw.example.com" || conn.GatewaySource != cliconn.SourceFlag {
			t.Errorf("gateway = %q (%v), want the flag value", conn.GatewayURL, conn.GatewaySource)
		}
	})

	t.Run("RELIANT_GATEWAY_URL wins over derivation", func(t *testing.T) {
		isolateCLI(t)
		t.Setenv(cliconn.EnvGatewayURL, "https://gw-from-env.example.com")
		conn, err := resolveWithArgs(t)
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.GatewayURL != "https://gw-from-env.example.com" || conn.GatewaySource != cliconn.SourceEnv {
			t.Errorf("gateway = %q (%v), want the env value", conn.GatewayURL, conn.GatewaySource)
		}
	})

	t.Run("gateway follows RELIANT_SERVER_URL instead of the default one", func(t *testing.T) {
		isolateCLI(t)
		// "eu" is a host whose leading label is not the `api` service name,
		// so derivation takes the prefixing branch.
		t.Setenv(cliconn.EnvServerURL, "https://eu.reliantapi.com")
		conn, err := resolveWithArgs(t)
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		const want = "https://gateway-eu.reliantapi.com"
		if conn.GatewayURL != want || conn.GatewaySource != cliconn.SourceDerived {
			t.Errorf("gateway = %q (%v), want %q derived from the resolved server", conn.GatewayURL, conn.GatewaySource, want)
		}
	})

	t.Run("an explicitly empty --gateway derives from the server", func(t *testing.T) {
		isolateCLI(t)
		conn, err := resolveWithArgs(t, "--server", "https://eu.reliantapi.com", "--gateway", "")
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.GatewayURL != "https://gateway-eu.reliantapi.com" || conn.GatewaySource != cliconn.SourceDerived {
			t.Errorf("gateway = %q (%v), want it derived from --server", conn.GatewayURL, conn.GatewaySource)
		}
	})

	t.Run("gateway follows an explicit --server", func(t *testing.T) {
		isolateCLI(t)
		conn, err := resolveWithArgs(t, "--server", "https://reliantapi.com")
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.GatewayURL != "https://gateway.reliantapi.com" {
			t.Errorf("gateway = %q, want it derived from --server", conn.GatewayURL)
		}
	})

	t.Run("localhost keeps its own host and port", func(t *testing.T) {
		isolateCLI(t)
		conn, err := resolveWithArgs(t, "--server", "http://localhost:3091")
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		if conn.GatewayURL != "http://localhost:3091" {
			t.Errorf("gateway = %q, want the localhost server as-is", conn.GatewayURL)
		}
	})

	// prod's api-server is api.reliantapi.com, whose gateway is
	// gateway.reliantapi.com — NOT gateway-api.reliantapi.com, which does not
	// resolve. The `api` label names the SERVICE, not an environment, so
	// prefixing it the way an env label is prefixed invents a dead host. This
	// shipped: the packaged app derived gateway-api.<domain> and the daemon
	// could never reach a gateway.
	t.Run("an api. server derives the sibling gateway. host", func(t *testing.T) {
		isolateCLI(t)
		conn, err := resolveWithArgs(t, "--server", "https://api.reliantapi.com")
		if err != nil {
			t.Fatalf("ResolveServer: %v", err)
		}
		const want = "https://gateway.reliantapi.com"
		if conn.GatewayURL != want {
			t.Errorf("gateway = %q, want %q (gateway-api.reliantapi.com does not exist)", conn.GatewayURL, want)
		}
	})
}

func TestResolveConnectionCredential(t *testing.T) {
	probe := func(t *testing.T, args ...string) (*cliconn.Connection, error) {
		t.Helper()
		var conn *cliconn.Connection
		var resErr error
		p := &cobra.Command{Use: "probe", RunE: func(cmd *cobra.Command, _ []string) error {
			conn, resErr = cliconn.ResolveConnection(cmd)
			return nil
		}}
		root := NewRootCmd()
		authCmd, _, err := root.Find([]string{"auth"})
		if err != nil {
			t.Fatal(err)
		}
		authCmd.AddCommand(p)
		root.SetOut(&bytes.Buffer{})
		root.SetErr(&bytes.Buffer{})
		root.SetArgs(append([]string{"auth", "probe"}, args...))
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		return conn, resErr
	}
	const server = "http://localhost:3091"

	t.Run("uses the login stored for the resolved server", func(t *testing.T) {
		isolateCLI(t)
		loginFor(t, server, "rlat_stored")
		conn, err := probe(t, "--server", server)
		if err != nil || conn.Token != "rlat_stored" {
			t.Fatalf("got %+v %v", conn, err)
		}
	})

	t.Run("RELIANT_TOKEN beats the stored login", func(t *testing.T) {
		isolateCLI(t)
		loginFor(t, server, "rlat_stored")
		t.Setenv(cliconn.EnvToken, "rlat_env")
		conn, err := probe(t, "--server", server)
		if err != nil || conn.Token != "rlat_env" || conn.TokenFrom != cliconn.EnvToken {
			t.Fatalf("got %+v %v", conn, err)
		}
	})

	t.Run("RELIANT_TOKEN is trimmed", func(t *testing.T) {
		isolateCLI(t)
		t.Setenv(cliconn.EnvToken, "  rlat_env \n")
		conn, err := probe(t, "--server", server)
		if err != nil || conn.Token != "rlat_env" {
			t.Fatalf("got %+v %v", conn, err)
		}
	})

	t.Run("a login for another server is never used", func(t *testing.T) {
		isolateCLI(t)
		loginFor(t, "http://localhost:4000", "rlat_other")
		_, err := probe(t, "--server", server)
		if err == nil {
			t.Fatal("a login stored for another server must not be presented")
		}
		for _, want := range []string{server, "reliant auth login --server " + server, cliconn.EnvToken} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q should name %q", err, want)
			}
		}
	})
}

// fakeProjectService serves ListProjects and records the bearer it saw.
type fakeProjectService struct {
	reliantv1connect.UnimplementedProjectServiceHandler
	sawBearer string
	sawClient string
}

func (f *fakeProjectService) ListProjects(_ context.Context, req *connect.Request[reliantv1.ListProjectsRequest]) (*connect.Response[reliantv1.ListProjectsResponse], error) {
	f.sawBearer = req.Header().Get("Authorization")
	f.sawClient = req.Header().Get(transport.ReliantClientHeader)
	return connect.NewResponse(&reliantv1.ListProjectsResponse{
		Projects: []*reliantv1.Project{{Id: "p-1", Name: "demo", Path: "/work/demo"}},
	}), nil
}

// TestProjectListUsesTheServersLogin: `project list --server X` reaches X with
// the login stored for X.
func TestProjectListUsesTheServersLogin(t *testing.T) {
	fake := &fakeProjectService{}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewProjectServiceHandler(fake))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	const token = "rlat_ctx000000000000000000000000000000"
	isolateCLI(t)
	loginFor(t, srv.URL, token)

	var stdout, stderr bytes.Buffer
	root := NewRootCmd()
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"project", "list", "--server", srv.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("project list failed: %v (stderr: %s)", err, stderr.String())
	}

	if !strings.Contains(stdout.String(), "p-1") {
		t.Errorf("project list output missing the served project:\n%s", stdout.String())
	}
	if fake.sawBearer != "Bearer "+token {
		t.Errorf("server saw Authorization %q, want the stored token", fake.sawBearer)
	}
	// The CLI names itself, so a server can refuse a version below its floor.
	if want := "cli/" + strings.TrimPrefix(version.Get().Version, "v"); fake.sawClient != want {
		t.Errorf("server saw %s %q, want %q", transport.ReliantClientHeader, fake.sawClient, want)
	}
}

// TestUnreachableServerErrorNamesTargetAndSource pins the diagnosis the old
// "dial tcp [::1]:8080: connection refused" could not give: which server, and
// why the CLI chose it.
func TestUnreachableServerErrorNamesTargetAndSource(t *testing.T) {
	// Bind then close, so the port is real but nothing is listening.
	dead := httptest.NewServer(http.NewServeMux())
	deadURL := dead.URL
	dead.Close()

	isolateCLI(t)
	t.Setenv(cliconn.EnvServerURL, deadURL)
	loginFor(t, deadURL, "rlat_dev00000000000000000000000000000")

	var stdout, stderr bytes.Buffer
	root := NewRootCmd()
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs([]string{"project", "list"})
	err := root.Execute()
	if err == nil {
		t.Fatal("expected an error against a dead server")
	}
	for _, want := range []string{deadURL, "RELIANT_SERVER_URL", "cannot reach Reliant server"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should contain %q:\n%s", want, err)
		}
	}
}

// commandDirs are the packages that hold the CLI's commands and the connection
// they use, relative to this one.
var commandDirs = []string{".", "../usercmd", "../cliconn", "../cliconn/cliconntest"}

// connectionFile is the one file that reads the target flags and builds the
// HTTP client.
var connectionFile = filepath.Join("../cliconn", "connection.go")

// TestNoCommandReadsTargetFlagsDirectly keeps the fix from eroding: the target
// flags have no package-level variable, and cliconn's connection.go is the only
// file allowed to read them off the command. A command that reaches for the raw
// --server value is a command that ignores the selected context, which is the
// exact bug this file exists to prevent.
func TestNoCommandReadsTargetFlagsDirectly(t *testing.T) {
	forbidden := []string{
		`Lookup("server")`, `GetString("server")`,
		`Lookup("gateway")`, `GetString("gateway")`,
		`Lookup(flagServer)`, `Lookup(flagGateway)`,
	}

	for _, dir := range commandDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("reading package dir: %v", err)
		}
		for _, e := range entries {
			name := filepath.Join(dir, e.Name())
			if e.IsDir() || !strings.HasSuffix(name, ".go") || name == connectionFile || name == "connection_test.go" {
				continue
			}
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatalf("reading %s: %v", name, err)
			}
			for _, bad := range forbidden {
				if bytes.Contains(src, []byte(bad)) {
					t.Errorf("%s reads a target flag directly (%s) — resolve through cliconn.ResolveServer/ResolveConnection instead", name, bad)
				}
			}
		}
	}
}
