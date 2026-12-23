// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

func snapshotMessages() []*reliantv1.DaemonMessage {
	return []*reliantv1.DaemonMessage{
		{Message: &reliantv1.DaemonMessage_LoadProjectConfigsResponse{LoadProjectConfigsResponse: &reliantv1.LoadProjectConfigsResponse{}}},
		{Message: &reliantv1.DaemonMessage_ProjectConfigDelta{ProjectConfigDelta: &reliantv1.ProjectConfigDelta{}}},
	}
}

func commandReply(id string) *reliantv1.DaemonMessage {
	return &reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_DaemonCommandResponse{
		DaemonCommandResponse: &reliantv1.DaemonCommandResponse{RequestId: id, Success: true},
	}}
}

// After a reconnect the daemon uploads every project's config snapshot. On a
// slow uplink that took 80s, and because the replies queued behind them, every
// command to the machine timed out for as long (prod, 2026-12-22). A reply is
// sent as soon as the message on the wire is done, whatever snapshots wait.
func TestRunSender_AReplyOvertakesWaitingSnapshots(t *testing.T) {
	s := newGatewaySession()
	onWire := make(chan *reliantv1.DaemonMessage)
	uplink := make(chan struct{})
	go s.runSender(senderFunc(func(msg *reliantv1.DaemonMessage) error {
		onWire <- msg
		<-uplink
		return nil
	}))
	defer s.drain(time.Second)

	const rounds = 5
	for range rounds {
		for _, msg := range snapshotMessages() {
			go func() { _ = s.send(msg) }()
		}
	}
	require.True(t, isConfigSnapshot(waitSent(t, onWire)))

	require.NoError(t, s.send(commandReply("ping")))
	require.NoError(t, s.send(commandReply("list")))
	uplink <- struct{}{}
	assert.Equal(t, "ping", waitSent(t, onWire).GetDaemonCommandResponse().GetRequestId())
	uplink <- struct{}{}
	assert.Equal(t, "list", waitSent(t, onWire).GetDaemonCommandResponse().GetRequestId())

	for range rounds*len(snapshotMessages()) - 1 {
		uplink <- struct{}{}
		assert.True(t, isConfigSnapshot(waitSent(t, onWire)), "no snapshot is lost")
	}
	uplink <- struct{}{}
}

// A goroutine holding a snapshot is released when its session ends.
func TestSend_ASnapshotDoesNotOutliveItsSession(t *testing.T) {
	s := newGatewaySession()
	returned := make(chan error, 1)
	go func() { returned <- s.send(snapshotMessages()[0]) }()
	s.end()
	select {
	case err := <-returned:
		assert.ErrorIs(t, err, errSessionEnded)
	case <-time.After(5 * time.Second):
		t.Fatal("send still blocked after the session ended")
	}
}

type countedBody struct {
	io.ReadCloser
	n *atomic.Int64
}

func (b countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.n.Add(int64(n))
	return n, err
}

type echoGateway struct {
	reliantv1connect.UnimplementedToolsDaemonServiceHandler
	got chan *reliantv1.DaemonMessage
}

func (g *echoGateway) ConnectDaemon(_ context.Context, stream *connect.BidiStream[reliantv1.DaemonMessage, reliantv1.ServerMessage]) error {
	for {
		msg, err := stream.Receive()
		if err != nil {
			return nil
		}
		g.got <- msg
	}
}

// A snapshot crosses the uplink compressed and arrives whole.
func TestGatewayClient_CompressesASnapshot(t *testing.T) {
	gateway := &echoGateway{got: make(chan *reliantv1.DaemonMessage, 1)}
	path, handler := reliantv1connect.NewToolsDaemonServiceHandler(gateway)
	var onWire atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		r.Body = countedBody{r.Body, &onWire}
		handler.ServeHTTP(w, r)
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	memory := []byte(strings.Repeat("Load the skill before guessing.\n", 1<<15))
	stream := newGatewayClient(srv.Client(), srv.URL).ConnectDaemon(t.Context())
	require.NoError(t, stream.Send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_ProjectConfigDelta{
		ProjectConfigDelta: &reliantv1.ProjectConfigDelta{SnapshotIfCompacted: &reliantv1.ProjectConfigSnapshot{ProjectMemoryMd: memory}},
	}}))

	got := waitSent(t, gateway.got)
	assert.Equal(t, memory, got.GetProjectConfigDelta().GetSnapshotIfCompacted().GetProjectMemoryMd())
	assert.Less(t, onWire.Load(), int64(len(memory)/4))
	require.NoError(t, stream.CloseRequest())
	require.NoError(t, stream.CloseResponse())
}
