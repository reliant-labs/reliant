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
	m := g.attachStuck(t, "m-1")

	opened := time.Now()
	resp := g.request(t, http.MethodGet, "/5173/", "m-1", g.grant(t, "m-1", "/5173/"), nil)
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusGatewayTimeout, resp.StatusCode, string(body))
	require.GreaterOrEqual(t, time.Since(opened), maxAge)
	m.released(t)
}

// attachStuck attaches daemonID over a session that accepts no stream, with
// every stream the session may have waiting for the machine to accept it
// already opened: the next open cannot complete until the session ends.
func (g *gateway) attachStuck(t *testing.T, daemonID string) *machine {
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
	return &machine{tunnel: tunnel}
}

// abandoned is how many of the tunnel's stream opens are pending after
// their requests gave up.
func (m *machine) abandoned() int {
	m.tunnel.mu.Lock()
	defer m.tunnel.mu.Unlock()
	return m.tunnel.abandonedOpens
}

// Requests whose streams cannot open leave at most abandonedOpenCap opens
// pending: past it the tunnel answers limit at once and starts no open. The
// session ending gives every place back.
func TestAbandonedStreamOpensAreCapped(t *testing.T) {
	g := newGateway(t, Config{MaxConnectionAge: 100 * time.Millisecond}, nil)
	m := g.attachStuck(t, "m-1")

	var timedOut, limited int
	for range abandonedOpenCap + 8 {
		resp := g.request(t, http.MethodGet, "/5173/", "m-1", g.grant(t, "m-1", "/5173/"), nil)
		switch resp.StatusCode {
		case http.StatusGatewayTimeout:
			require.Zero(t, limited, "a request timed out after the cap was reached")
			timedOut++
		case http.StatusTooManyRequests:
			require.Equal(t, ErrorLimit, resp.Header.Get(HeaderError))
			limited++
		default:
			t.Fatalf("status %d", resp.StatusCode)
		}
	}
	require.GreaterOrEqual(t, timedOut, abandonedOpenCap)
	require.GreaterOrEqual(t, limited, 5)
	require.Equal(t, abandonedOpenCap, m.abandoned(), "no open was started past the cap")
	m.released(t)

	m.tunnel.Close(nil)
	testkit.Eventually(t, "every abandoned open returning", func() bool { return m.abandoned() == 0 })
}

// A burst of requests on a healthy tunnel, every one holding a stream open
// for a moment, never meets the cap on abandoned opens.
func TestABurstOfRequestsIsNotCapped(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	m := g.attach(t, "m-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	const burst = 200
	codes := make(chan int, burst)
	grant := g.grant(t, "m-1", "/5173/")
	for range burst {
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
	for range burst {
		require.Equal(t, http.StatusOK, testkit.Receive(t, "an answer", (<-chan int)(codes)))
	}
	require.Zero(t, m.abandoned())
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
