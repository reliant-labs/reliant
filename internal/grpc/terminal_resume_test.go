// Copyright (c) 2026 Reliant Labs
package grpc

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/gorilla/websocket"
	natstest "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/daemonstate"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/handlers/terminal"
	"github.com/reliant-labs/reliant/internal/handlers/tools_daemon"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

const (
	resumeUser    = "user-terminal-resume"
	resumeSession = "shell-1"
)

type resumeUserToken struct{}

func (resumeUserToken) ValidateToken(string) (*auth.JWTClaims, error) {
	return &auth.JWTClaims{Sub: resumeUser}, nil
}

// shellDaemon is one stream of a daemon that keeps one shell.
type shellDaemon struct {
	stream     *connect.BidiStreamForClient[reliantv1.DaemonMessage, reliantv1.ServerMessage]
	cancel     context.CancelFunc
	id         string
	sendMu     sync.Mutex
	subscribes chan string
	sizes      chan [2]uint32
	closed     chan struct{}
}

func (d *shellDaemon) send(msg *reliantv1.DaemonMessage) {
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	_ = d.stream.Send(msg)
}

func (d *shellDaemon) output(text string) {
	d.send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_TerminalOutput{
		TerminalOutput: &reliantv1.TerminalOutputMessage{SessionId: resumeSession, Data: []byte(text)}}})
}

func (d *shellDaemon) serve() {
	defer close(d.closed)
	for {
		msg, err := d.stream.Receive()
		if err != nil {
			return
		}
		if cmd := msg.GetDaemonCommand(); cmd != nil {
			payload := []byte(`{"success":true}`)
			if cmd.GetCommandType() == "terminal.create" {
				payload = []byte(`{"session_id":"` + resumeSession + `","pid":7}`)
			}
			d.send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_DaemonCommandResponse{
				DaemonCommandResponse: &reliantv1.DaemonCommandResponse{RequestId: cmd.GetRequestId(), CommandType: cmd.GetCommandType(), Success: true, Payload: payload}}})
		}
		if sub := msg.GetTerminalOutputSubscribe(); sub != nil {
			d.subscribes <- sub.GetSessionId()
		}
		if size := msg.GetTerminalResize(); size != nil {
			d.sizes <- [2]uint32{size.GetCols(), size.GetRows()}
		}
	}
}

// drop ends the stream without a word, as a daemon replacing itself does.
func (d *shellDaemon) drop() {
	d.cancel()
	_ = d.stream.CloseResponse() // a parked Receive does not see the cancel
	<-d.closed
}

func dialShellDaemon(t *testing.T, url, bearer, id string) *shellDaemon {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	client := reliantv1connect.NewToolsDaemonServiceClient(priorKnowledgeClient(), url, connect.WithGRPC())
	d := &shellDaemon{stream: client.ConnectDaemon(ctx), cancel: cancel,
		subscribes: make(chan string, 8), sizes: make(chan [2]uint32, 8), closed: make(chan struct{})}
	d.stream.RequestHeader().Set("Authorization", "Bearer "+bearer)
	require.NoError(t, d.stream.Send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_Register{
		Register: &reliantv1.DaemonRegister{Hostname: "shell-host", Platform: "linux", DaemonType: "local", DaemonId: id, MovesOnDrain: true}}}))
	d.id = nextMessage(t, d.stream, "the registration ack", func(m *reliantv1.ServerMessage) bool {
		return m.GetRegistrationAck() != nil
	}).GetRegistrationAck().GetDaemonId()
	go d.serve()
	return d
}

func receiveWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(20 * time.Second):
		t.Fatalf("no %s", what)
		panic("unreachable")
	}
}

type terminalFrame struct {
	Type      string `json:"type"`
	Data      string `json:"data"`
	Code      string `json:"code"`
	SessionID string `json:"session_id"`
	Resumable bool   `json:"resumable"`
}

// An open terminal keeps its shell when the daemon's stream ends and comes
// back, through the real websocket handler, router, NATS bridge, gateway
// listener and lease table: the order in which a real gateway writes the
// lease, goes live and announces itself is what the resubscribe relies on.
func TestTerminalKeepsItsShellAcrossDaemonStreams(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	opts := natstest.DefaultTestOptions
	opts.Port = -1
	natsServer := natstest.RunServer(&opts)
	t.Cleanup(natsServer.Shutdown)
	nc, err := nats.Connect(natsServer.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)

	authority := tokenauthority.NewMemory()
	gateway, err := tools_daemon.New(tools_daemon.Deps{Refetch: chatupdates.NewFromORM(repo.ORM(), repo, nil), Logger: slog.Default(), Config: &config.Config{}, Projects: store.NewProjectExtStore(repo.ORM()), Access: projectaccess.NewFromORM(repo.ORM()), Installs: store.NewProjectDaemonExtStore(repo.ORM()), Catalogs: machinecatalog.NewFromORM(repo.ORM(), repo), Attachments: store.NewDaemonAttachmentExtStore(repo.ORM()), LocalModels: store.NewDaemonExtStore(repo.ORM()), Repo: rowreads.WithRepo(repo), Checkouts: store.NewProjectDaemonDetachmentExtStore(repo.ORM()), Pools: store.NewMachinePoolExtStore(repo.ORM()),
		MachineStats: tools_daemon.MachineStatsSelection{}, StatePublisher: daemonstate.NewPublisher(nc)})
	require.NoError(t, err)
	bridge := toolexec.NewNATSToolBridge(nc, nil, gateway)
	gateway.AddConnectionListener(bridge)
	t.Cleanup(func() { _ = bridge.Close() })
	url := serveDaemonListener(t, newTestDaemonListener(t, authority, gateway))
	minted, err := authority.MintForUser(context.Background(), tokenauthority.MintRequest{
		UserID: resumeUser, Name: "resume", Scopes: []fat.Scope{fat.ScopeDaemonConnect}})
	require.NoError(t, err)

	daemon := dialShellDaemon(t, url, minted.Plaintext, "")
	router := toolexec.NewNATSDaemonRouter(nc, toolexec.WithDatabase(rowreads.Of(repo)))
	api := httptest.NewServer(terminal.TerminalWSHandler(router, resumeUserToken{}))
	t.Cleanup(api.Close)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(api.URL, "http")+"/?token=t", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.Close() })
	_ = ws.SetReadDeadline(time.Now().Add(60 * time.Second))
	next := func() terminalFrame {
		t.Helper()
		var f terminalFrame
		require.NoError(t, ws.ReadJSON(&f))
		return f
	}

	require.Equal(t, terminalFrame{Type: "init", SessionID: resumeSession, Resumable: true}, next())
	require.Equal(t, resumeSession, receiveWithin(t, daemon.subscribes, "first subscribe"))
	require.NoError(t, ws.WriteJSON(map[string]any{"type": "resize", "cols": 90, "rows": 20}))
	require.Equal(t, [2]uint32{90, 20}, receiveWithin(t, daemon.sizes, "resize"))
	daemon.output("before")
	require.Equal(t, terminalFrame{Type: "output", Data: "before"}, next())

	for _, text := range []string{"second stream", "third stream"} {
		daemon.drop()
		require.Equal(t, terminalFrame{Type: "paused"}, next())
		daemon = dialShellDaemon(t, url, minted.Plaintext, daemon.id)
		require.Equal(t, resumeSession, receiveWithin(t, daemon.subscribes, "resubscribe"))
		require.Equal(t, terminalFrame{Type: "resumed"}, next())
		require.Equal(t, [2]uint32{90, 19}, receiveWithin(t, daemon.sizes, "size nudge"))
		require.Equal(t, [2]uint32{90, 20}, receiveWithin(t, daemon.sizes, "size"))
		daemon.output(text)
		require.Equal(t, terminalFrame{Type: "output", Data: text}, next())
		require.Empty(t, daemon.subscribes, "subscribed twice on one stream")
	}

	// It comes back without the shell.
	daemon.drop()
	require.Equal(t, terminalFrame{Type: "paused"}, next())
	daemon = dialShellDaemon(t, url, minted.Plaintext, daemon.id)
	receiveWithin(t, daemon.subscribes, "resubscribe")
	daemon.send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_TerminalSessionEvent{TerminalSessionEvent: &reliantv1.TerminalSessionEvent{
		SessionId: resumeSession, EventType: reliantv1.TerminalSessionEvent_EVENT_TYPE_ERROR, Message: "session not found: " + resumeSession}}})
	frame := next()
	if frame.Type == "resumed" {
		frame = next()
	}
	require.Equal(t, terminalFrame{Type: "error", Code: "session_gone", Data: "session not found: " + resumeSession}, frame)
}
