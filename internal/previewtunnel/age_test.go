// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// active is how many of the machine's connections are open: a request the
// listener is still serving holds one.
func (m *machine) active() int {
	m.tunnel.mu.Lock()
	defer m.tunnel.mu.Unlock()
	return m.tunnel.active
}

// released waits for every connection the machine held to be given back:
// the listener has stopped serving them.
func (m *machine) released(t *testing.T) {
	t.Helper()
	testkit.Eventually(t, "the connection given back", func() bool { return m.active() == 0 }, testkit.Within(10*time.Second))
}

// frame is one WebSocket message larger than half the tunnel's smallest
// burst (64 KiB): two of them cannot both pass at one byte a second.
var frame = make([]byte, 60_000)

// A connection waiting for bandwidth still ends at the maximum age, in
// either direction, and gives back the bandwidth it was waiting for.
func TestMaxAgeEndsAConnectionWaitingForBandwidth(t *testing.T) {
	const maxAge = 200 * time.Millisecond
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	webSocket := func(browser func(*websocket.Conn)) func(*testing.T, *gateway, *machine) {
		return func(t *testing.T, g *gateway, m *machine) {
			ws := g.dialWebSocketRaw(t, "m-1", 5173)
			browser(ws)
			require.NoError(t, ws.SetReadDeadline(time.Now().Add(10*time.Second)))
			var err error
			for err == nil {
				_, _, err = ws.ReadMessage()
			}
			var netErr net.Error
			require.False(t, errors.As(err, &netErr) && netErr.Timeout(), "the WebSocket outlived the maximum age: %v", err)
		}
	}
	sendFrames := func(c *websocket.Conn) {
		for range 2 {
			_ = c.WriteMessage(websocket.BinaryMessage, frame)
		}
	}
	for name, tc := range map[string]struct {
		machine http.HandlerFunc
		client  func(*testing.T, *gateway, *machine)
	}{
		"a response": {
			machine: func(w http.ResponseWriter, _ *http.Request) {
				for range 2 {
					_, _ = w.Write(frame)
				}
			},
			client: func(t *testing.T, g *gateway, m *machine) {
				read := make(chan error, 1)
				go func() {
					req, _ := http.NewRequest(http.MethodGet, g.url+"/5173/", nil)
					req.Header.Set(HeaderDaemon, "m-1")
					req.Header.Set(HeaderAuthorization, g.key.Grant(t, "m-1", 5173))
					resp, err := http.DefaultClient.Do(req)
					if err == nil {
						_, err = io.ReadAll(resp.Body)
						_ = resp.Body.Close()
					}
					read <- err
				}()
				m.released(t)
				require.Error(t, testkit.Receive(t, "the response ending", (<-chan error)(read)), "the response was cut short")
			},
		},
		"a WebSocket, to the browser": {
			machine: wsHandler(upgrader, sendFrames),
			client:  webSocket(func(*websocket.Conn) {}),
		},
		"a WebSocket, to the machine": {
			machine: wsHandler(upgrader, func(*websocket.Conn) {}),
			client:  webSocket(sendFrames),
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGateway(t, Config{MaxConnectionAge: maxAge, MaxBytesPerSecond: 1}, nil)
			m := g.attach(t, "m-1", tc.machine)
			opened := time.Now()
			tc.client(t, g, m)
			m.released(t)
			require.GreaterOrEqual(t, time.Since(opened), maxAge)
			testkit.Eventually(t, "nothing still waiting for bandwidth", func() bool {
				return m.tunnel.toMachine.Tokens() >= 0 && m.tunnel.fromMach.Tokens() >= 0
			}, testkit.Within(10*time.Second))
		})
	}
}

// wsHandler upgrades, runs then, and reads until the WebSocket ends.
func wsHandler(upgrader websocket.Upgrader, then func(*websocket.Conn)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		then(c)
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}
}

// A client that stops reading and sends nothing cannot hold a connection
// past the maximum age, upgraded or not.
func TestMaxAgeEndsAConnectionToAStalledClient(t *testing.T) {
	const maxAge = 300 * time.Millisecond
	chunk := make([]byte, 64<<10)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	for name, tc := range map[string]struct {
		machine http.HandlerFunc
		request string
	}{
		"a response": {
			machine: func(w http.ResponseWriter, _ *http.Request) {
				for {
					if _, err := w.Write(chunk); err != nil {
						return
					}
				}
			},
		},
		"a WebSocket": {
			machine: func(w http.ResponseWriter, r *http.Request) {
				c, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer c.Close()
				for {
					if err := c.WriteMessage(websocket.BinaryMessage, chunk); err != nil {
						return
					}
				}
			},
			request: "Upgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGateway(t, Config{MaxConnectionAge: maxAge, MaxBytesPerSecond: 1 << 30}, nil)
			m := g.attach(t, "m-1", tc.machine)

			conn, err := net.Dial("tcp", strings.TrimPrefix(g.url, "http://"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			_, err = fmt.Fprintf(conn, "GET /5173/ HTTP/1.1\r\nHost: gateway\r\n%s: m-1\r\n%s: %s\r\n%s\r\n",
				HeaderDaemon, HeaderAuthorization, g.key.Grant(t, "m-1", 5173), tc.request)
			require.NoError(t, err)
			testkit.Eventually(t, "the connection open", func() bool { return m.active() == 1 })
			// The client neither reads nor sends from here on.
			m.released(t)
		})
	}
}

// A request whose stream to the machine cannot open is answered at the
// maximum age, not left waiting, and gives its connection back.
func TestMaxAgeAnswersARequestWhoseStreamCannotOpen(t *testing.T) {
	const maxAge = 300 * time.Millisecond
	g := newGateway(t, Config{MaxConnectionAge: maxAge}, nil)
	m, _ := g.attachStuck(t, "m-1")

	opened := time.Now()
	resp := g.request(t, http.MethodGet, "/5173/", "m-1", g.grant(t, "m-1", "/5173/"), nil)
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusGatewayTimeout, resp.StatusCode, string(body))
	require.GreaterOrEqual(t, time.Since(opened), maxAge)
	m.released(t)
}

// attachStuck attaches daemonID over a session that accepts no stream, with
// every stream the session may have waiting for the machine to accept it
// already opened: the next open cannot complete until the session ends, or
// the machine starts serving it (the returned func).
func (g *gateway) attachStuck(t *testing.T, daemonID string) (*machine, func(http.Handler)) {
	t.Helper()
	gwSide, machineSide := net.Pipe()
	session, err := yamux.Server(machineSide, YamuxConfig())
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	tunnel, err := g.r.Attach(daemonID, "user-1", gwSide)
	require.NoError(t, err)
	for range YamuxConfig().AcceptBacklog {
		_, err := tunnel.session.Open()
		require.NoError(t, err)
	}
	serve := func(h http.Handler) {
		srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second}
		go func() { _ = srv.Serve(session) }()
		t.Cleanup(func() { _ = srv.Close() })
	}
	return &machine{tunnel: tunnel}, serve
}

// pending is how many stream opens the tunnel has in progress.
func (m *machine) pending() int {
	m.tunnel.mu.Lock()
	defer m.tunnel.mu.Unlock()
	return m.tunnel.pendingOpens
}

// get sends n requests for m-1 at once and returns their statuses.
func (g *gateway) get(t *testing.T, n int) []int {
	t.Helper()
	codes := make(chan int, n)
	grant := g.grant(t, "m-1", "/5173/")
	for range n {
		go func() {
			req, _ := http.NewRequest(http.MethodGet, g.url+"/5173/", nil)
			req.Header.Set(HeaderDaemon, "m-1")
			req.Header.Set(HeaderAuthorization, grant)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				codes <- 0
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	out := make([]int, 0, n)
	for range n {
		out = append(out, testkit.Receive(t, "an answer", (<-chan int)(codes)))
	}
	return out
}

// Requests whose streams cannot open, however many expire together, leave at
// most MaxConnections + stuckOpenAllowance opens pending: past it the tunnel
// answers limit at once and starts no open. Once the machine accepts streams
// again every place comes back and the same session serves.
func TestPendingStreamOpensAreBounded(t *testing.T) {
	const maxConns = 4
	bound := maxConns + stuckOpenAllowance
	g := newGateway(t, Config{MaxConnectionAge: 100 * time.Millisecond, MaxConnections: maxConns}, nil)
	m, serve := g.attachStuck(t, "m-1")

	var timedOut, limited int
	for range 6 { // 24 requests, a connection cap's worth at a time
		for _, code := range g.get(t, maxConns) {
			switch code {
			case http.StatusGatewayTimeout:
				timedOut++
			case http.StatusTooManyRequests:
				limited++
			default:
				t.Fatalf("status %d", code)
			}
		}
		require.LessOrEqual(t, m.pending(), bound)
	}
	require.Equal(t, bound, timedOut, "each request until the bound waited for its open")
	require.Equal(t, 6*maxConns-bound, limited)
	require.Equal(t, bound, m.pending())

	// At the bound the next request is refused and starts no open.
	resp := g.request(t, http.MethodGet, "/5173/", "m-1", g.grant(t, "m-1", "/5173/"), nil)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	require.Equal(t, ErrorLimit, resp.Header.Get(HeaderError))
	require.Equal(t, bound, m.pending())
	m.released(t)

	serve(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	testkit.Eventually(t, "every pending open returning", func() bool { return m.pending() == 0 })
	require.Equal(t, []int{http.StatusOK}, g.get(t, 1), "the same session serves again")
	require.Zero(t, m.pending())
}

// The session ending gives back every place its stuck opens held.
func TestPendingStreamOpensReturnWhenTheSessionEnds(t *testing.T) {
	g := newGateway(t, Config{MaxConnectionAge: 100 * time.Millisecond, MaxConnections: 4}, nil)
	m, _ := g.attachStuck(t, "m-1")
	g.get(t, 4)
	require.Equal(t, 4, m.pending())
	m.tunnel.Close(nil)
	testkit.Eventually(t, "every pending open returning", func() bool { return m.pending() == 0 })
}

// 200 requests at once on a healthy tunnel, each holding an open for a
// moment, all pass, and give every place back.
func TestABurstOfRequestsIsNotCapped(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	m := g.attach(t, "m-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	for _, code := range g.get(t, 200) {
		require.Equal(t, http.StatusOK, code)
	}
	require.Zero(t, m.pending())
}

// dialWebSocketRaw opens a WebSocket to the machine's port, reading nothing.
func (g *gateway) dialWebSocketRaw(t *testing.T, daemonID string, port int) *websocket.Conn {
	t.Helper()
	header := http.Header{}
	header.Set(HeaderDaemon, daemonID)
	header.Set(HeaderAuthorization, g.key.Grant(t, daemonID, port))
	ws, resp, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://%s/%d/hmr", strings.TrimPrefix(g.url, "http://"), port), header)
	require.NoError(t, err)
	_ = resp.Body.Close()
	t.Cleanup(func() { _ = ws.Close() })
	return ws
}

// A client that starts sending a body and stops cannot hold its connection
// past the maximum age, whatever the machine does with the body; a body that
// arrives in full leaves the connection to its next request untouched.
func TestMaxAgeEndsAStalledUpload(t *testing.T) {
	const maxAge = 300 * time.Millisecond
	reads := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "read %d", n)
	})
	for name, tc := range map[string]struct {
		machine http.Handler
		client  func(*testing.T, *net.TCPConn)
	}{
		"the machine reads the body": {machine: reads, client: func(*testing.T, *net.TCPConn) {}},
		"the machine answers without reading it": {
			machine: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("early")) }),
			client:  func(*testing.T, *net.TCPConn) {},
		},
		"the client half-closes": {
			machine: reads,
			client:  func(t *testing.T, c *net.TCPConn) { require.NoError(t, c.CloseWrite()) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGateway(t, Config{MaxConnectionAge: maxAge}, nil)
			reached := make(chan struct{}, 1)
			m := g.attach(t, "m-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached <- struct{}{}
				tc.machine.ServeHTTP(w, r)
			}))
			conn := g.dialRaw(t)
			g.sendUpload(t, conn, 1_000_000, "x")
			testkit.Receive(t, "the request reaching the machine", (<-chan struct{})(reached))
			tc.client(t, conn)
			m.released(t)
		})
	}

	t.Run("the next request on the connection keeps its own age", func(t *testing.T) {
		t.Parallel()
		const age = 500 * time.Millisecond
		g := newGateway(t, Config{MaxConnectionAge: age}, nil)
		m := g.attach(t, "m-1", reads)
		conn := g.dialRaw(t)
		br := bufio.NewReader(conn)
		first := time.Now()
		g.sendUpload(t, conn, 1, "x")
		require.Equal(t, "read 1", readBody(t, br))

		// Choreography, not a wait for a condition: the second request
		// starts well after the first, and its body is finished only after
		// the first request's age has passed, inside its own.
		// forge:lint-disable-next-line forge-test-fixed-sleep: the gap between the two requests is what is tested
		<-time.After(300 * time.Millisecond)
		g.sendUpload(t, conn, 2, "y")
		// forge:lint-disable-next-line forge-test-fixed-sleep: the body must finish after the first request's age, inside the second's
		<-time.After(time.Until(first.Add(age + 100*time.Millisecond)))
		_, err := conn.Write([]byte("z"))
		require.NoError(t, err)
		require.Equal(t, "read 2", readBody(t, br))
		m.released(t)
	})
}

// dialRaw is a TCP connection to the gateway's listener.
func (g *gateway) dialRaw(t *testing.T) *net.TCPConn {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(g.url, "http://"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn.(*net.TCPConn)
}

// sendUpload writes a POST for m-1's port 5173 announcing a body of length
// bytes, and the first bytes of it.
func (g *gateway) sendUpload(t *testing.T, conn net.Conn, length int, first string) {
	t.Helper()
	_, err := fmt.Fprintf(conn, "POST /5173/upload HTTP/1.1\r\nHost: gateway\r\n%s: m-1\r\n%s: %s\r\nContent-Length: %d\r\n\r\n%s",
		HeaderDaemon, HeaderAuthorization, g.key.Grant(t, "m-1", 5173), length, first)
	require.NoError(t, err)
}

// readBody reads one response off br and returns its body; it must be a 200.
func readBody(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	resp, err := http.ReadResponse(br, nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	return string(b)
}
