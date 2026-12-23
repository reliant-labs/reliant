// Copyright (c) 2026 Reliant Labs
package streamconn

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// pipeStream is one end of an in-memory message stream: what it Sends the
// other end Receives. Abort makes its own Receive and Send return.
type pipeStream struct {
	in, out   chan []byte
	aborted   chan struct{}
	abortOnce sync.Once
	// peerDone is the other end's aborted channel: a peer that went away
	// ends this side's Receive with EOF.
	peerDone chan struct{}
}

func newPipe(buffer int) (*pipeStream, *pipeStream) {
	ab, ba := make(chan []byte, buffer), make(chan []byte, buffer)
	a := &pipeStream{in: ba, out: ab, aborted: make(chan struct{})}
	b := &pipeStream{in: ab, out: ba, aborted: make(chan struct{})}
	a.peerDone, b.peerDone = b.aborted, a.aborted
	return a, b
}

func (p *pipeStream) Send(data []byte) error {
	select {
	case p.out <- data:
		return nil
	case <-p.aborted:
		return errors.New("aborted")
	case <-p.peerDone:
		return io.ErrClosedPipe
	}
}

func (p *pipeStream) Receive() ([]byte, error) {
	select {
	case data := <-p.in:
		return data, nil
	case <-p.aborted:
		return nil, errors.New("aborted")
	case <-p.peerDone:
		// What the peer sent before it went away is received first, as on
		// a real stream.
		select {
		case data := <-p.in:
			return data, nil
		default:
			return nil, io.EOF
		}
	}
}

func (p *pipeStream) abort() { p.abortOnce.Do(func() { close(p.aborted) }) }

func connPair(t *testing.T, buffer, maxFrame int) (*Conn, *Conn) {
	t.Helper()
	a, b := newPipe(buffer)
	ca := New(a, Options{Abort: a.abort, MaxFrame: maxFrame})
	cb := New(b, Options{Abort: b.abort, MaxFrame: maxFrame})
	t.Cleanup(func() {
		_ = ca.Close()
		_ = cb.Close()
		ca.Wait()
		cb.Wait()
	})
	return ca, cb
}

func TestBytesArriveInOrderAcrossFrames(t *testing.T) {
	ca, cb := connPair(t, 4, 7)
	payload := make([]byte, 100_003)
	_, _ = rand.Read(payload)

	go func() {
		_, _ = ca.Write(payload)
	}()
	got := make([]byte, len(payload))
	_, err := io.ReadFull(cb, got)
	require.NoError(t, err)
	require.Equal(t, payload, got)
}

// A Read parked on a silent stream returns at its deadline, and a deadline
// moved into the future lets the next Read wait again.
func TestReadDeadline(t *testing.T) {
	ca, cb := connPair(t, 1, 0)
	require.NoError(t, cb.SetReadDeadline(time.Now().Add(20*time.Millisecond)))
	_, err := cb.Read(make([]byte, 1))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	var ne net.Error
	require.ErrorAs(t, err, &ne)
	require.True(t, ne.Timeout(), "a deadline is a timeout, as net.Conn's are")

	require.NoError(t, cb.SetReadDeadline(time.Time{}))
	go func() { _, _ = ca.Write([]byte("x")) }()
	buf := make([]byte, 1)
	_, err = cb.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "x", string(buf))
}

// A Write blocked behind a peer that stopped reading returns at its deadline,
// and the Conn takes no more writes: the stream is mid-message.
func TestWriteDeadlineBreaksTheConn(t *testing.T) {
	a, _ := newPipe(0) // nothing ever receives on the other end
	ca := New(a, Options{Abort: a.abort, MaxFrame: 4})
	t.Cleanup(func() {
		_ = ca.Close()
		ca.Wait()
	})
	require.NoError(t, ca.SetWriteDeadline(time.Now().Add(20*time.Millisecond)))
	_, err := ca.Write([]byte("0123456789"))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)

	require.NoError(t, ca.SetWriteDeadline(time.Time{}))
	_, err = ca.Write([]byte("more"))
	require.ErrorIs(t, err, os.ErrDeadlineExceeded, "a write deadline that left a message in flight breaks the Conn")
}

// Close returns parked Reads and Writes at once, aborts the stream, and Wait
// then returns: nothing is left using it.
func TestCloseReleasesEverything(t *testing.T) {
	a, _ := newPipe(0)
	c := New(a, Options{Abort: a.abort})

	readErr := make(chan error, 1)
	go func() {
		_, err := c.Read(make([]byte, 1))
		readErr <- err
	}()
	writeErr := make(chan error, 1)
	go func() {
		_, err := c.Write([]byte("blocked: nobody reads"))
		writeErr <- err
	}()

	require.NoError(t, c.Close())
	require.ErrorIs(t, testkit.Receive(t, "the parked Read", readErr), net.ErrClosed)
	require.ErrorIs(t, testkit.Receive(t, "the parked Write", writeErr), net.ErrClosed)
	waited := make(chan struct{})
	go func() {
		c.Wait()
		close(waited)
	}()
	testkit.Receive(t, "Wait", (<-chan struct{})(waited))
	require.NoError(t, c.Close(), "Close is idempotent")
}

// What was received before the peer ended is read before the end itself.
func TestReceivedBytesComeBeforeEOF(t *testing.T) {
	ca, cb := connPair(t, 4, 0)
	_, err := ca.Write([]byte("last words"))
	require.NoError(t, err)
	require.NoError(t, ca.Close())

	got, err := io.ReadAll(cb)
	require.NoError(t, err, "a peer's clean end reads as io.EOF, which ReadAll swallows")
	require.Equal(t, "last words", string(got))
}

// yamux runs over a pair of Conns as it does in the preview tunnel: streams
// opened on one side are accepted on the other, both directions carry data,
// and closing the session releases every goroutine.
func TestYamuxOverConns(t *testing.T) {
	ca, cb := connPair(t, 8, 0)
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	client, err := yamux.Client(ca, cfg)
	require.NoError(t, err)
	server, err := yamux.Server(cb, cfg)
	require.NoError(t, err)
	defer func() {
		_ = client.Close()
		_ = server.Close()
	}()

	go func() {
		for {
			s, err := server.Accept()
			if err != nil {
				return
			}
			go func() {
				defer s.Close()
				_, _ = io.Copy(s, s)
			}()
		}
	}()

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := client.Open()
			if !assertNoError(t, err) {
				return
			}
			defer s.Close()
			payload := make([]byte, 512<<10)
			_, _ = rand.Read(payload)
			go func() { _, _ = s.Write(payload) }()
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(s, got); assertNoError(t, err) && !bytes.Equal(payload, got) {
				t.Error("echoed bytes differ")
			}
		}()
	}
	wg.Wait()
}

func assertNoError(t *testing.T, err error) bool {
	t.Helper()
	if err != nil {
		t.Error(err)
		return false
	}
	return true
}
