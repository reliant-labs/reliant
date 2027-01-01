// Copyright (c) 2025 Reliant Labs
//
//go:build e2e

package stories

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/golang-jwt/jwt/v5"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/serverkit"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/encoding/protojson"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	typedconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplaneroutes"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/gitpublish"
	reliantgrpc "github.com/reliant-labs/reliant/internal/grpc"
	"github.com/reliant-labs/reliant/internal/handlers/tools_daemon"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	userconfig "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/shellaudit"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/bootstrap"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
)

// The rig behind story 16 (run_with_secrets, end to end).
//
// REAL: Postgres (pgtest), the Temporal dev server and the production worker,
// the production approval service the owner approves on, the production
// run_with_secrets tool (preview, card, execute), the production
// secretexec.Client with the real secret_exec_tickets store, reliant's real
// redeem route (controlplaneroutes.NewSecretExecRedeemHandler, internal-service JWT
// included), an embedded NATS server, the gateway (ToolsDaemonService, the
// NATSToolBridge, the daemon listener and its token auth), the NATSDaemonRouter
// the worker sends daemon commands through, and the daemon runtime itself
// (daemonruntime.Start: its registration with the exec.secret_env capability,
// exec.prepare, exec.run with sealed secrets, the masker, the shell audit
// log), running a real script in a real git checkout.
//
// FAKED: the control plane (an httptest server for /internal/secrets/resolve-exec
// that redeems the ticket on the real route and seals its stored values with
// secretexec.Seal to the ticket's key; it enforces no secret:use grant or
// step-up), the control plane's ListUsableSecrets (fakeSecretLister), the
// scripted LLM, and rigMachines, a copy of internal/app's unexported
// secretExecMachines adapter (RunMachine, Prepare over the real router).
// The story harness's tool executor stays the in-process one (run_with_secrets
// is server-placed, so it runs in the worker's ExecuteTools activity), but
// its daemon client is a RemoteClient over the rig's NATS router to the real
// daemon, so exec.run, the command with sealed secrets, travels the bus.

const (
	rigSecretValue = "cfk_live_e2e/Tok+en=7f3a9&z"
	rigSecretVar   = "CLOUDFLARE_API_TOKEN"
	rigSecretName  = "CLOUDFLARE_API_TOKEN"
	rigVersion     = 7
	rigInternalKey = "e2e-internal-service-secret-0123456789abcdef"
	rigUserBearer  = "Bearer "
)

// fakeSecretLister is the control plane's ListUsableSecrets as the owner
// sees it: one hosted, usable secret.
type fakeSecretLister struct{ envID string }

func (f fakeSecretLister) ListUsableSecrets(_ context.Context, _ string, flt tools.SecretFilter) (tools.SecretListing, error) {
	s := tools.UsableSecret{
		OrgID: "org-e2e", OrgName: "Reliant", Project: "reliant", Environment: "prod", EnvironmentID: f.envID,
		Protected: true, Name: rigSecretName, Store: "hosted", Exec: tools.SecretExecAllowed,
		Metadata: &tools.UsableSecretMetadata{IsSet: true, CurrentVersion: rigVersion},
	}
	if (flt.Project != "" && flt.Project != s.Project) ||
		(flt.Environment != "" && flt.Environment != s.Environment && flt.Environment != s.EnvironmentID) ||
		!strings.Contains(strings.ToLower(s.Name), strings.ToLower(flt.NameContains)) {
		return tools.SecretListing{}, nil
	}
	return tools.SecretListing{Secrets: []tools.UsableSecret{s}}, nil
}

// cpExchange is one request the worker made of the fake control plane, and
// what the control plane answered.
type cpExchange struct {
	Request  []byte
	Response []byte
	Status   int
}

// fakeCP is the control plane's /internal/secrets/resolve-exec.
type fakeCP struct {
	t         *testing.T
	srv       *httptest.Server
	redeemSrv *httptest.Server
	store     secretexec.Store
	value     string
	envID     string

	mu        sync.Mutex
	exchanges []cpExchange
	redeems   []cpExchange
}

func newFakeCP(t *testing.T, ticketStore secretexec.Store, envID string) *fakeCP {
	t.Helper()
	cp := &fakeCP{t: t, store: ticketStore, value: rigSecretValue, envID: envID}
	// reliant's real redeem route, behind its real internal-service auth.
	keys, err := auth.NewInternalServiceKeys(rigInternalKey, "")
	require.NoError(t, err)
	mux := http.NewServeMux()
	mux.Handle(secretexec.RedeemPath, controlplaneroutes.NewSecretExecRedeemHandler(ticketStore, keys))
	cp.redeemSrv = httptest.NewServer(mux)
	t.Cleanup(cp.redeemSrv.Close)
	cp.srv = httptest.NewServer(http.HandlerFunc(cp.resolve))
	t.Cleanup(cp.srv.Close)
	return cp
}

func (c *fakeCP) requestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.exchanges)
}

// bytes is every request and response of both hops, for the leak scan.
func (c *fakeCP) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b bytes.Buffer
	for _, group := range [][]cpExchange{c.exchanges, c.redeems} {
		for _, e := range group {
			fmt.Fprintf(&b, "%d\n%s\n%s\n", e.Status, e.Request, e.Response)
		}
	}
	return b.Bytes()
}

func (c *fakeCP) reply(w http.ResponseWriter, ex *cpExchange, status int, body []byte) {
	ex.Status, ex.Response = status, body
	c.mu.Lock()
	c.exchanges = append(c.exchanges, *ex)
	c.mu.Unlock()
	if status == http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (c *fakeCP) resolve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	ex := &cpExchange{Request: raw}
	// The worker authenticates with the internal-service JWT.
	claims := jwt.MapClaims{}
	tok, err := jwt.ParseWithClaims(strings.TrimPrefix(r.Header.Get("Authorization"), rigUserBearer), claims,
		func(*jwt.Token) (any, error) { return []byte(rigInternalKey), nil }, jwt.WithValidMethods([]string{"HS256"}))
	if r.Method != http.MethodPost || r.URL.Path != secretexec.ResolvePath || err != nil || !tok.Valid {
		c.reply(w, ex, http.StatusUnauthorized, []byte("unauthorized"))
		return
	}
	var req struct {
		TicketID           string            `json:"ticket_id"`
		Refs               []stepsecrets.Ref `json:"refs"`
		ArgvSHA256         string            `json:"argv_sha256"`
		RecipientPublicKey string            `json:"recipient_public_key"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		c.reply(w, ex, http.StatusBadRequest, []byte("invalid request"))
		return
	}
	// Redeem on reliant's real route, exactly as the control plane does.
	redeemBody, _ := json.Marshal(secretexec.RedeemRequest{TicketID: req.TicketID, RefsSHA256: stepsecrets.RefsDigest(req.Refs), ArgvSHA256: req.ArgvSHA256})
	token, err := auth.SignInternalServiceToken(rigInternalKey)
	require.NoError(c.t, err)
	rr, err := http.NewRequestWithContext(r.Context(), http.MethodPost, c.redeemSrv.URL+secretexec.RedeemPath, bytes.NewReader(redeemBody))
	require.NoError(c.t, err)
	rr.Header.Set("Authorization", rigUserBearer+token)
	resp, err := http.DefaultClient.Do(rr)
	require.NoError(c.t, err)
	meta, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	c.mu.Lock()
	c.redeems = append(c.redeems, cpExchange{Request: redeemBody, Response: meta, Status: resp.StatusCode})
	c.mu.Unlock()
	if resp.StatusCode != http.StatusOK {
		c.reply(w, ex, http.StatusForbidden, []byte("secret ticket was not accepted"))
		return
	}
	var md secretexec.Metadata
	require.NoError(c.t, json.Unmarshal(meta, &md))
	// The key sealed to is the TICKET's, and the request echoes it.
	if md.RecipientPublicKey != req.RecipientPublicKey {
		c.reply(w, ex, http.StatusForbidden, []byte("secret ticket was not accepted"))
		return
	}
	pub, err := secretexec.DecodeKey(md.RecipientPublicKey)
	require.NoError(c.t, err)
	values := []map[string]any{}
	for _, ref := range req.Refs {
		if ref.Environment != c.envID || ref.Name != rigSecretName {
			c.reply(w, ex, http.StatusForbidden, []byte("no such secret"))
			return
		}
		sealed, err := secretexec.Seal(pub, secretexec.SecretRef{Environment: ref.Environment, Name: ref.Name}, []byte(c.value))
		require.NoError(c.t, err)
		values = append(values, map[string]any{"environment": ref.Environment, "name": ref.Name, "environment_id": c.envID, "version": rigVersion, "protected": true, "sealed": sealed})
	}
	body, _ := json.Marshal(map[string]any{"exec_id": "cp-exec-e2e", "values": values})
	c.reply(w, ex, http.StatusOK, body)
}

// busTap records every message on the embedded NATS server, both directions
// of every request and reply.
type busTap struct {
	mu   sync.Mutex
	msgs []busMessage
}

type busMessage struct {
	Subject string
	Header  nats.Header
	Data    []byte
}

func (b *busTap) bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out bytes.Buffer
	for _, m := range b.msgs {
		fmt.Fprintf(&out, "%s %v\n", m.Subject, m.Header)
		out.Write(m.Data)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func (b *busTap) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.msgs)
}

// logTap is every slog and log record of this process, at debug level and
// unredacted: the worker and the daemon handlers run in it.
type logTap struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logTap) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logTap) bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]byte(nil), l.buf.Bytes()...)
}

// rigMachines is internal/app's secretExecMachines (run_with_secrets' reach
// to the run's own machine: resolve it, prepare), copied because it is
// unexported, with the daemon pinned by id and the commands it sends recorded.
type rigMachines struct {
	rig *secretRig

	mu   sync.Mutex
	sent []string
	// afterKeygenPrepare runs once the machine has answered the execution's
	// exec.prepare (the one that makes the key), before exec.run is sent.
	afterKeygenPrepare func()
}

var _ tools.SecretExecMachines = (*rigMachines)(nil)

func (m *rigMachines) commands() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sent...)
}

func (m *rigMachines) RunMachine(ctx context.Context, userID string) (tools.SecretExecMachine, error) {
	d, err := store.NewDaemonExtStore(m.rig.stack.Repo.ORM()).GetDaemon(ctx, m.rig.daemonID)
	if svcerr.IsNotFound(err) {
		return tools.SecretExecMachine{DaemonID: m.rig.daemonID}, nil
	}
	if err != nil {
		return tools.SecretExecMachine{}, err
	}
	if d.UserID != userID {
		return tools.SecretExecMachine{}, fmt.Errorf("the run's machine is not the chat owner's")
	}
	name := d.Name
	if name == "" && d.Hostname != nil {
		name = *d.Hostname
	}
	return tools.SecretExecMachine{DaemonID: d.ID, Name: name, SecretExec: gitpublish.HasCapability(d.Capabilities, secretexec.Capability)}, nil
}

func (m *rigMachines) Prepare(ctx context.Context, userID, daemonID string, req secretexec.PrepareRequest) (secretexec.PrepareResponse, error) {
	var resp secretexec.PrepareResponse
	if err := m.send(ctx, userID, daemonID, secretexec.CommandPrepare, req, &resp, 60_000); err != nil {
		return resp, err
	}
	if req.Keygen {
		m.mu.Lock()
		hook := m.afterKeygenPrepare
		m.afterKeygenPrepare = nil
		m.mu.Unlock()
		if hook != nil {
			hook()
		}
	}
	return resp, nil
}

// rigSender is the CommandSender of the tool's daemon client: what
// run_with_secrets runs its command through (ctx.Daemon). In production that
// is a RemoteClient over the NATS router; here it is the same over the rig's
// router, pinned to the real daemon, with each command recorded.
type rigSender struct{ m *rigMachines }

func (r rigSender) SendDaemonCommand(ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	r.m.mu.Lock()
	r.m.sent = append(r.m.sent, commandType)
	r.m.mu.Unlock()
	return r.m.rig.router.SendDaemonCommandToDaemon(ctx, r.m.rig.userID, r.m.rig.daemonID, commandType, payload, timeoutMs)
}

func (m *rigMachines) send(ctx context.Context, userID, daemonID, command string, req, resp any, timeoutMs int32) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.sent = append(m.sent, command)
	m.mu.Unlock()
	raw, err := m.rig.router.SendDaemonCommandToDaemon(ctx, userID, daemonID, command, payload, timeoutMs)
	if err != nil {
		return fmt.Errorf("daemon command %s: %w", command, err)
	}
	return json.Unmarshal(raw, resp)
}

// secretRig is one machine (a real daemon), its gateway, NATS and the fake
// control plane, for one user.
type secretRig struct {
	t     *testing.T
	stack *Stack

	envID    string
	cp       *fakeCP
	resolver secretexec.Resolver
	machines *rigMachines

	nc      *nats.Conn
	router  *toolexec.NATSDaemonRouter
	bus     *busTap
	logs    *logTap
	gateway string
	tokens  *tokenauthority.Memory

	dataDir  string
	checkout string
	daemonID string
	userID   string

	mu        sync.Mutex
	chats     []string
	workflows []string
}

// newSecretRig starts everything that does not depend on the story's user:
// NATS and its tap, the gateway, the fake control plane, the resolver, and
// the capture of every log record. startDaemon attaches the machine once the
// harness has made its user.
func newSecretRig(t *testing.T) *secretRig {
	t.Helper()
	stack := requireStack(t)
	// The daemon never touches the developer's ~/.reliant.
	userconfig.UseUserConfigDirForTest(t, t.TempDir())
	t.Setenv("HOME", t.TempDir())
	// The daemon runtime records its data directory for the whole process and
	// never clears it; restored after the daemon stops, so no later test in
	// this binary runs credentialed commands as a daemon whose data directory
	// is gone, under the real home (reliant bug b23fdd37).
	prevDataDir := daemonpolicy.DaemonDataDir()
	t.Cleanup(func() { daemonpolicy.SetDaemonDataDir(prevDataDir) })

	rig := &secretRig{t: t, stack: stack, envID: "7b0c5a0e-3f0d-4b7a-9a43-1d1c2f3e4a5b", bus: &busTap{}, logs: &logTap{},
		dataDir: t.TempDir(), checkout: t.TempDir(), tokens: tokenauthority.NewMemory()}
	rig.machines = &rigMachines{rig: rig}

	// Every log record, unredacted, from the first moment.
	prevSlog, prevOut := slog.Default(), log.Writer()
	slog.SetDefault(slog.New(slog.NewTextHandler(rig.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prevSlog); log.SetOutput(prevOut) })

	// NATS, with a tap on every subject.
	opts := natstest.DefaultTestOptions
	opts.Port = -1
	srv := natstest.RunServer(&opts)
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(5*time.Second), "embedded NATS did not start")
	tap, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(tap.Close)
	_, err = tap.Subscribe(">", func(m *nats.Msg) {
		rig.bus.mu.Lock()
		defer rig.bus.mu.Unlock()
		rig.bus.msgs = append(rig.bus.msgs, busMessage{Subject: m.Subject, Header: m.Header, Data: append([]byte(nil), m.Data...)})
	})
	require.NoError(t, err)
	require.NoError(t, tap.Flush())
	rig.nc, err = nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(rig.nc.Close)

	// The gateway: the real ToolsDaemonService behind the NATS bridge and the
	// daemon listener, authenticating the daemon's token.
	repo := stack.Repo
	toolsSvc, err := tools_daemon.New(tools_daemon.Deps{Refetch: chatupdates.NewFromORM(repo.ORM(), repo, nil), Logger: slog.Default(), Config: &typedconfig.Config{},
		Projects: store.NewProjectExtStore(repo.ORM()), Access: projectaccess.NewFromORM(repo.ORM()), Installs: store.NewProjectDaemonExtStore(repo.ORM()),
		Catalogs:    machinecatalog.NewFromORM(repo.ORM(), repo),
		Attachments: store.NewDaemonAttachmentExtStore(repo.ORM()), LocalModels: store.NewDaemonExtStore(repo.ORM()), Repo: rowreads.WithRepo(repo),
		Checkouts: store.NewProjectDaemonDetachmentExtStore(repo.ORM()), Pools: store.NewMachinePoolExtStore(repo.ORM()),
		MachineStats:    tools_daemon.MachineStatsSelection{},
		ResultPublisher: toolexec.NewToolResultPublisher(rig.nc)})
	require.NoError(t, err)
	bridge := toolexec.NewNATSToolBridge(rig.nc, nil, toolsSvc)
	toolsSvc.AddConnectionListener(bridge)
	require.NoError(t, bridge.Start())
	t.Cleanup(func() { _ = bridge.Close() })
	rig.gateway = serveRigGateway(t, rig.tokens, toolsSvc)
	rig.router = toolexec.NewNATSDaemonRouter(rig.nc, toolexec.WithDatabase(rowreads.Of(repo)))

	// The control plane and the worker's client of it.
	ticketStore := store.NewSecretExecTicketExtStore(repo.ORM())
	rig.cp = newFakeCP(t, ticketStore, rig.envID)
	rig.resolver, err = secretexec.New(secretexec.Deps{
		Store:  ticketStore,
		Worker: &configv1.WorkerConfig{HostedActionsUrl: rig.cp.srv.URL},
		Sign:   func() (string, error) { return auth.SignInternalServiceToken(rigInternalKey) },
	})
	require.NoError(t, err)
	return rig
}

// install is the WithToolsOptions edit that gives the story's factory the
// secret-exec dependencies the hosted worker has.
func (r *secretRig) install(o *tools.ToolsOptions) {
	o.SecretLister = fakeSecretLister{envID: r.envID}
	o.SecretExecMachines = r.machines
	o.SecretExecResolver = r.resolver
}

// daemonClient is the client the tool's context carries for this chat: a
// RemoteClient over the rig's NATS router to the real daemon, as the worker's
// RemoteExecutor builds one, so an exec.run with sealed secrets travels the bus.
func (r *secretRig) daemonClient() daemon.Client {
	return daemon.NewRemoteClient(rigSender{r.machines}, "")
}

func serveRigGateway(t *testing.T, tokens *tokenauthority.Memory, svc *tools_daemon.Service) string {
	t.Helper()
	daemonAuth, err := reliantgrpc.NewDaemonAuth(tokens)
	require.NoError(t, err)
	chain, err := reliantgrpc.NewDaemonChain(reliantgrpc.DaemonChainDeps{Auth: daemonAuth})
	require.NoError(t, err)
	listener, err := reliantgrpc.NewDaemonListener(reliantgrpc.DaemonListenerDeps{BindAddress: "127.0.0.1", Chain: chain,
		Routes: serverkit.RoutesFunc(func(mux *http.ServeMux, opts ...connect.HandlerOption) []string {
			svc.Register(mux, opts...)
			return []string{reliantv1connect.ToolsDaemonServiceName}
		})})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, listener.Listen(ctx))
	ran := make(chan error, 1)
	go func() { ran <- listener.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-ran })
	return "http://" + listener.Addr().String()
}

// startDaemon runs the real daemon runtime for h's user, with the checkout the
// scripts live in, and waits until it is attached.
func (r *secretRig) startDaemon(h *Harness) {
	t := r.t
	t.Helper()
	r.userID = h.UserID
	minted, err := r.tokens.MintForUser(context.Background(), tokenauthority.MintRequest{UserID: h.UserID, Name: "story-16", Scopes: []fat.Scope{fat.ScopeDaemonConnect}})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemonruntime.Start(ctx, daemonruntime.StartOptions{BootstrapConfig: bootstrap.DaemonBootstrapConfig{
			AuthToken: minted.Plaintext, GRPCURL: r.gateway, TLSMode: bootstrap.TLSModeH2C,
			DataDir: r.dataDir, Name: "story-16-laptop", ServerURL: "http://e2e.invalid",
		}})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Errorf("the daemon did not stop within 30s")
		}
	})
	require.Eventually(t, func() bool {
		ds, err := rowreads.Of(h.Stack.Repo).ListDaemonsByUserID(context.Background(), h.UserID)
		if err != nil {
			return false
		}
		for _, d := range ds {
			if d.ID == "" || d.Capabilities == nil {
				continue
			}
			if attached, err := rowreads.Of(h.Stack.Repo).IsDaemonIDAttached(context.Background(), d.ID, time.Minute); err == nil && attached && gitpublish.HasCapability(d.Capabilities, secretexec.Capability) {
				r.daemonID = d.ID
				return true
			}
		}
		return false
	}, time.Minute, 50*time.Millisecond, "the daemon attaches to the gateway and registers exec.secret_env")
}

// gitCheckout makes r.checkout a git repository holding files (relative path
// -> content, 0755), committed.
func (r *secretRig) gitCheckout(files map[string]string) {
	t := r.t
	t.Helper()
	for name, content := range files {
		path := filepath.Join(r.checkout, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o755))
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=e2e", "-c", "user.email=e2e@example.com", "commit", "-q", "-m", "scripts"}} {
		cmd := exec.Command("git", append([]string{"-C", r.checkout}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
	}
}

func (r *secretRig) track(chatID, workflowID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.chats = append(r.chats, chatID)
	r.workflows = append(r.workflows, workflowID)
}

// ---------------------------------------------------------------------------
// Sinks: every place the value must never reach.
// ---------------------------------------------------------------------------

// secretSink is one place, how to read it, and how to plant a string in it
// (to prove the scan reads it).
type secretSink struct {
	name    string
	collect func() []byte
	plant   func(text string)
}

func (r *secretRig) rows(query string, args ...any) []byte {
	r.t.Helper()
	var out string
	err := r.stack.Repo.ORM().Bun().NewRaw("SELECT COALESCE(json_agg(row_to_json(x)), '[]')::text FROM ("+query+") x", args...).Scan(context.Background(), &out)
	require.NoError(r.t, err)
	return []byte(out)
}

func (r *secretRig) chatList() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.chats...)
}

func (r *secretRig) workflowList() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.workflows...)
}

func (r *secretRig) exec(query string, args ...any) {
	r.t.Helper()
	_, err := r.stack.Repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(r.t, err)
}

// sinks lists every sink of the chats the rig has run.
func (r *secretRig) sinks(h *Harness) []secretSink {
	chatArr := func() []string { return r.chatList() }
	byChat := func(q string) []byte {
		var all []byte
		for _, id := range chatArr() {
			all = append(all, r.rows(q, id)...)
		}
		return all
	}
	return []secretSink{
		{"transcript", func() []byte {
			return append(byChat("SELECT * FROM messages WHERE chat_id = ?"),
				byChat("SELECT b.* FROM message_content_blocks b JOIN messages m ON m.id = b.message_id WHERE m.chat_id = ?")...)
		}, func(s string) {
			r.exec("UPDATE message_content_blocks SET content = COALESCE(content, '') || ? WHERE message_id IN (SELECT id FROM messages WHERE chat_id = ?)", s, chatArr()[0])
		}},
		{"tool_call_results", func() []byte {
			return byChat("SELECT r.* FROM tool_call_results r JOIN tool_calls c ON c.id = r.tool_call_id WHERE c.chat_id = ?")
		}, func(s string) {
			r.exec("UPDATE tool_call_results SET content = content || ? WHERE tool_call_id IN (SELECT id FROM tool_calls WHERE chat_id = ?)", s, chatArr()[0])
		}},
		{"tool_calls", func() []byte { return byChat("SELECT * FROM tool_calls WHERE chat_id = ?") }, func(s string) {
			r.exec("UPDATE tool_calls SET error_message = COALESCE(error_message, '') || ? WHERE chat_id = ?", s, chatArr()[0])
		}},
		{"approvals", func() []byte { return byChat("SELECT * FROM approvals WHERE chat_id = ?") }, func(s string) {
			r.exec("UPDATE approvals SET title = title || ? WHERE chat_id = ?", s, chatArr()[0])
		}},
		{"secret_exec_tickets", func() []byte { return byChat("SELECT * FROM secret_exec_tickets WHERE chat_id = ?") }, func(s string) {
			r.exec("UPDATE secret_exec_tickets SET id = id || ? WHERE chat_id = ?", s, chatArr()[0])
		}},
		{"model-input", func() []byte {
			var b bytes.Buffer
			for _, c := range h.LLM.StreamCalls() {
				raw, _ := json.Marshal(c)
				b.Write(raw)
				b.WriteByte('\n')
			}
			return b.Bytes()
		}, func(s string) {
			h.LLM.mu.Lock()
			defer h.LLM.mu.Unlock()
			h.LLM.streamCalls = append(h.LLM.streamCalls, LLMCall{Prompts: []string{s}})
		}},
		{"logs", r.logs.bytes, func(s string) { slog.Info("planted", "text", s) }},
		{"nats", r.bus.bytes, func(s string) {
			before := r.bus.count()
			require.NoError(r.t, r.nc.Publish("rig.planted", []byte(s)))
			require.NoError(r.t, r.nc.Flush())
			require.Eventually(r.t, func() bool { return r.bus.count() > before }, 5*time.Second, 10*time.Millisecond, "the tap saw the planted message")
		}},
		{"control-plane-hops", r.cp.bytes, func(s string) {
			r.cp.mu.Lock()
			defer r.cp.mu.Unlock()
			r.cp.exchanges = append(r.cp.exchanges, cpExchange{Request: []byte(s)})
		}},
		{"shell-audit", func() []byte {
			raw, _ := os.ReadFile(filepath.Join(r.dataDir, "logs", shellaudit.FileName))
			return raw
		}, func(s string) {
			f, err := os.OpenFile(filepath.Join(r.dataDir, "logs", shellaudit.FileName), os.O_APPEND|os.O_WRONLY, 0o600)
			require.NoError(r.t, err)
			_, err = f.WriteString(s + "\n")
			require.NoError(r.t, err)
			require.NoError(r.t, f.Close())
		}},
		{"temporal-history", func() []byte { return r.history(h) }, func(s string) {
			// A workflow nobody polls for still records its input.
			id := "planted-" + shortID()
			_, err := h.Stack.Temporal.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{ID: id, TaskQueue: "story-16-nobody-polls-" + id, WorkflowExecutionTimeout: time.Minute}, "PlantedWorkflow", s)
			require.NoError(r.t, err)
			r.mu.Lock()
			r.workflows = append(r.workflows, id)
			r.mu.Unlock()
		}},
	}
}

// history is the Temporal event history of every workflow the rig tracks:
// every activity's input and result, every signal.
func (r *secretRig) history(h *Harness) []byte {
	var out bytes.Buffer
	for _, id := range r.workflowList() {
		it := h.Stack.Temporal.GetWorkflowHistory(context.Background(), id, "", false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
		for it.HasNext() {
			ev, err := it.Next()
			require.NoError(r.t, err, "read history of %s", id)
			raw, err := protojson.Marshal(ev)
			require.NoError(r.t, err)
			out.Write(raw)
			out.WriteByte('\n')
		}
	}
	return out.Bytes()
}

// collect reads every sink.
func (r *secretRig) collect(h *Harness) []leakSink {
	var out []leakSink
	for _, s := range r.sinks(h) {
		out = append(out, leakSink{Name: s.name, Data: s.collect()})
	}
	return out
}

func sinkData(sinks []leakSink, name string) []byte {
	for _, s := range sinks {
		if s.Name == name {
			return s.Data
		}
	}
	return nil
}

// containsDeep reports whether needle is in data or in base64 inside it: how
// a test proves a sink is not empty of the traffic it is meant to watch.
func containsDeep(data []byte, needle string) bool {
	found := false
	var walk func(b []byte, depth int)
	walk = func(b []byte, depth int) {
		if found {
			return
		}
		if bytes.Contains(b, []byte(needle)) {
			found = true
			return
		}
		if depth >= leakScanDepth {
			return
		}
		for _, tok := range base64Token.FindAll(b, -1) {
			if dec, err := base64.StdEncoding.DecodeString(string(tok)); err == nil {
				walk(dec, depth+1)
			} else if dec, err := base64.RawStdEncoding.DecodeString(string(tok)); err == nil {
				walk(dec, depth+1)
			}
		}
	}
	walk(data, 0)
	return found
}
