// Copyright (c) 2026 Reliant Labs
//go:build linux

package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

const (
	testDaemonID = "daemon-selfupdate-e2e"
	testUserID   = "user-selfupdate-e2e"
	// gatewayHeartbeat is the stub's ServerHeartbeat interval (the real
	// gateway's is 15s); each acknowledges the newest daemon heartbeat read,
	// as the real one does.
	gatewayHeartbeat = time.Second
)

// received is one message the daemon sent, when, and on which stream: 1 for
// the first the gateway accepted, 2 for the next.
type received struct {
	at     time.Time
	stream int
	msg    *reliantv1.DaemonMessage
}

// gateway is the daemon-gateway as the daemon sees it. It accepts
// registrations, acknowledges heartbeats and tool results, pings each new
// stream, and keeps every message.
type gateway struct {
	reliantv1connect.UnimplementedToolsDaemonServiceHandler
	url  string
	stop chan struct{}

	mu       sync.Mutex
	messages []received
	streams  int
	ended    map[int]time.Time    // when each stream ended
	current  *gatewayStream       // nil while no stream is open
	refuse   string               // the version whose registrations are refused
	deny     bool                 // the next registration is denied permission
	accept   func(version string) // called, with mu held, before a registration is accepted
	nextID   int
	changed  chan struct{} // closed, and replaced, on every change
}

type gatewayStream struct {
	send chan *reliantv1.ServerMessage
	drop chan struct{} // closed by denyNext
	done chan struct{}
}

func startGateway(t *testing.T) *gateway {
	t.Helper()
	g := &gateway{stop: make(chan struct{}), changed: make(chan struct{}), ended: map[int]time.Time{}}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewToolsDaemonServiceHandler(g))
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true) // gRPC over h2c, as the daemon dials http://
	srv.Start()
	g.url = srv.URL
	t.Cleanup(func() {
		close(g.stop)
		srv.Close()
	})
	return g
}

func (g *gateway) changedLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// WhoAmI names the account of a token given with `daemon start --token`.
func (g *gateway) WhoAmI(context.Context, *connect.Request[reliantv1.WhoAmIRequest]) (*connect.Response[reliantv1.WhoAmIResponse], error) {
	return connect.NewResponse(&reliantv1.WhoAmIResponse{UserId: testUserID}), nil
}

func (g *gateway) ConnectDaemon(ctx context.Context, stream *connect.BidiStream[reliantv1.DaemonMessage, reliantv1.ServerMessage]) error {
	first, err := stream.Receive()
	if err != nil {
		return err
	}
	register := first.GetRegister()
	if register == nil {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("the first message is not a registration"))
	}

	s := &gatewayStream{send: make(chan *reliantv1.ServerMessage, 256), drop: make(chan struct{}), done: make(chan struct{})}
	g.mu.Lock()
	if accept := g.accept; accept != nil {
		accept(register.GetVersion())
	}
	if g.refuse != "" && register.GetVersion() == g.refuse {
		g.mu.Unlock()
		return connect.NewError(connect.CodeUnavailable, errors.New("this gateway accepts no registration of this build"))
	}
	if g.deny {
		g.deny = false
		g.mu.Unlock()
		return connect.NewError(connect.CodePermissionDenied, errors.New("this sign-in has no permission"))
	}
	g.streams++
	n := g.streams
	g.current = s
	g.messages = append(g.messages, received{at: time.Now(), stream: n, msg: first})
	// Queued before anybody can see the stream, so they are its first two.
	s.send <- &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_RegistrationAck{RegistrationAck: &reliantv1.RegistrationAck{
		Accepted: true, DaemonId: testDaemonID, UserId: testUserID,
	}}}
	s.send <- commandMessage(fmt.Sprintf("ping-%d", n), toolexec.LinkProbeCommand, nil)
	g.changedLocked()
	g.mu.Unlock()

	var acked int64 // the newest daemon heartbeat read; under g.mu
	var writer sync.WaitGroup
	writer.Go(func() {
		ticker := time.NewTicker(gatewayHeartbeat)
		defer ticker.Stop()
		for {
			var msg *reliantv1.ServerMessage
			select {
			case <-s.done:
				return
			case msg = <-s.send:
			case now := <-ticker.C:
				g.mu.Lock()
				hb := &reliantv1.ServerHeartbeat{Timestamp: now.Unix(), AckedDaemonHeartbeat: acked}
				g.mu.Unlock()
				msg = &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_Heartbeat{Heartbeat: hb}}
			}
			if stream.Send(msg) != nil {
				return // the read side sees the stream end too
			}
		}
	})
	defer func() {
		g.mu.Lock()
		if g.current == s {
			g.current = nil
		}
		g.ended[n] = time.Now()
		g.changedLocked()
		g.mu.Unlock()
		close(s.done)
		writer.Wait() // stream.Send must not run once the handler returned
	}()

	incoming := make(chan *reliantv1.DaemonMessage)
	ended := make(chan error, 1)
	go func() {
		for {
			msg, err := stream.Receive()
			if err != nil {
				ended <- err
				return
			}
			select {
			case incoming <- msg:
			case <-s.done:
				return
			}
		}
	}()
	for {
		select {
		case <-g.stop:
			return connect.NewError(connect.CodeUnavailable, errors.New("the test is over"))
		case <-s.drop:
			return connect.NewError(connect.CodeUnavailable, errors.New("this gateway dropped the stream"))
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ended:
			return err
		case msg := <-incoming:
			g.mu.Lock()
			g.messages = append(g.messages, received{at: time.Now(), stream: n, msg: msg})
			if hb := msg.GetHeartbeat(); hb != nil {
				acked = max(acked, hb.GetTimestamp())
			}
			g.changedLocked()
			g.mu.Unlock()
			if r := msg.GetToolResponse(); r != nil {
				s.enqueue(&reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_ToolResultAck{
					ToolResultAck: &reliantv1.ToolResultAck{RequestId: r.GetRequestId()},
				}})
			}
		}
	}
}

func (s *gatewayStream) enqueue(msg *reliantv1.ServerMessage) {
	select {
	case s.send <- msg:
	case <-s.done:
	}
}

func commandMessage(id, command string, payload []byte) *reliantv1.ServerMessage {
	return &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_DaemonCommand{DaemonCommand: &reliantv1.DaemonCommandRequest{
		RequestId: id, CommandType: command, Payload: payload, TimeoutMs: 30_000,
	}}}
}

// send puts msg on the open stream.
func (g *gateway) send(t *testing.T, msg *reliantv1.ServerMessage) {
	t.Helper()
	g.mu.Lock()
	s := g.current
	g.mu.Unlock()
	if s == nil {
		t.Fatal("the daemon has no stream open to send on")
	}
	s.enqueue(msg)
}

// openStream is the number of the stream that is open, 0 for none.
func (g *gateway) openStream() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.current == nil {
		return 0
	}
	return g.streams
}

// trySend puts msg on the open stream and returns its number, 0 when there is
// none.
func (g *gateway) trySend(msg *reliantv1.ServerMessage) int {
	g.mu.Lock()
	s, n := g.current, g.streams
	g.mu.Unlock()
	if s == nil {
		return 0
	}
	s.enqueue(msg)
	return n
}

func (g *gateway) requestID(kind string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nextID++
	return fmt.Sprintf("%s-%d", kind, g.nextID)
}

// refuseBuild makes the gateway refuse version's registrations from now on.
func (g *gateway) refuseBuild(version string) {
	g.mu.Lock()
	g.refuse = version
	g.mu.Unlock()
}

// denyNext drops the open stream and denies the next registration permission,
// once.
func (g *gateway) denyNext(t *testing.T) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.current == nil {
		t.Fatal("the daemon has no stream open to drop")
	}
	g.deny = true
	close(g.current.drop)
}

// all is every message received so far that pick selects, oldest first.
func (g *gateway) all(pick func(received) bool) []received {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []received
	for _, m := range g.messages {
		if pick(m) {
			out = append(out, m)
		}
	}
	return out
}

// wait returns the first message pick selects, received already or not. gone,
// when it closes first, ends the wait: the daemon exited.
func (g *gateway) wait(what string, within time.Duration, gone <-chan struct{}, pick func(received) bool) (received, error) {
	timeout := time.NewTimer(within)
	defer timeout.Stop()
	for seen := 0; ; {
		g.mu.Lock()
		messages, changed := g.messages, g.changed
		g.mu.Unlock()
		for ; seen < len(messages); seen++ {
			if pick(messages[seen]) {
				return messages[seen], nil
			}
		}
		select {
		case <-changed:
		case <-gone:
			return received{}, fmt.Errorf("the daemon exited before %s", what)
		case <-timeout.C:
			return received{}, fmt.Errorf("%s did not arrive within %s", what, within)
		}
	}
}

// gap is what a swap cost, as the gateway sees it.
type gap struct {
	// toRegistration is from the end of the old stream to the new image's
	// registration; toAnswer to its first answer (the ping every stream starts
	// with, unless another came first).
	toRegistration, toAnswer time.Duration
}

func (g gap) String() string {
	return fmt.Sprintf("registered %s and answered %s after the old stream ended",
		g.toRegistration.Round(time.Millisecond), g.toAnswer.Round(time.Millisecond))
}

// hasEnded reports whether stream n was registered and is over.
func (g *gateway) hasEnded(n int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ended := g.ended[n]
	return ended
}

// gapBefore measures the gap between stream n-1 and stream n.
func (d *daemon) gapBefore(n int) gap {
	d.t.Helper()
	answer := d.wait(fmt.Sprintf("the first answer on stream %d", n), testkit.DefaultWaitTimeout, func(r received) bool {
		return r.stream == n && (r.msg.GetDaemonCommandResponse() != nil || r.msg.GetToolResponse() != nil)
	})
	registered := d.gateway.all(func(r received) bool { return r.stream == n && r.msg.GetRegister() != nil })
	d.gateway.mu.Lock()
	last, ended := d.gateway.ended[n-1]
	d.gateway.mu.Unlock()
	if !ended || len(registered) == 0 {
		d.t.Fatalf("no stream %d and %d to measure between", n-1, n)
	}
	return gap{toRegistration: registered[0].at.Sub(last), toAnswer: answer.at.Sub(last)}
}
