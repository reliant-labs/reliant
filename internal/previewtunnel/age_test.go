// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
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
	gwSide, machineSide := net.Pipe()
	session, err := yamux.Server(machineSide, YamuxConfig()) // accepts no stream
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	tunnel, err := g.r.Attach("m-1", "user-1", gwSide)
	require.NoError(t, err)
	m := &machine{tunnel: tunnel}
	// Every stream the session may have waiting for the machine to accept
	// it: the next one cannot open.
	for range YamuxConfig().AcceptBacklog {
		_, err := tunnel.session.Open()
		require.NoError(t, err)
	}

	opened := time.Now()
	resp := g.request(t, http.MethodGet, "/5173/", "m-1", g.grant(t, "m-1", "/5173/"), nil)
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusGatewayTimeout, resp.StatusCode, string(body))
	require.GreaterOrEqual(t, time.Since(opened), maxAge)
	m.released(t)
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
