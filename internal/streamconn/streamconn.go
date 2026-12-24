// Copyright (c) 2026 Reliant Labs

// Package streamconn is a net.Conn over a message stream: each Write goes out
// as one or more messages, and Read returns the bytes of the messages received,
// in order. It is how a byte protocol (yamux, in the preview tunnel) rides one
// side of a gRPC bidirectional stream, the gateway's and the daemon's alike.
//
// The stream is driven by two goroutines of the Conn's own — one receiving,
// one sending — so a Read or Write can honour its deadline even while the
// stream is blocked, which a gRPC stream's own Send and Receive cannot. Close
// ends the Conn at once and asks the stream to stop (Options.Abort); Wait
// returns once both goroutines have returned, after which the stream is no
// longer used. A stream's owner calls Wait before it lets go of the stream
// (a handler before it returns: Connect forbids using a stream after).
//
// Leaf utility package: a net.Conn adapter with no collaborator to fake and
// no second implementation; the stream it drives is the caller's interface.
//
//forge:exclude-contract: a net.Conn adapter over a caller-supplied message stream; no I/O of its own
package streamconn

import (
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

// DefaultMaxFrame is the most bytes one message carries when
// Options.MaxFrame is unset: small enough that a frame never holds up the
// stream for long, large enough that the per-message cost is noise.
const DefaultMaxFrame = 32 << 10

// receiveBuffer is how many received messages wait for Read. Past it the
// receiving goroutine stops reading, and the stream's own flow control pushes
// back on the sender.
const receiveBuffer = 16

// Stream is one side of a message stream carrying bytes.
type Stream interface {
	// Send sends one message. It may block (flow control); it is only ever
	// called from one goroutine at a time.
	Send(data []byte) error
	// Receive returns the next message's bytes. io.EOF is the peer's clean
	// end. It is only ever called from one goroutine at a time.
	Receive() ([]byte, error)
}

// Options configures a Conn.
type Options struct {
	// Abort stops the stream: a Receive parked on it returns, and so does a
	// Send, now or soon (a server-side Send waits out flow control until the
	// listener's write-stall guard or the end of the request). Close calls
	// it once. Required: without it, Wait could never return while the peer
	// is silent.
	Abort func()
	// MaxFrame bounds the bytes one message carries; 0 is DefaultMaxFrame.
	MaxFrame int
	// LocalAddr and RemoteAddr are what the Conn reports; nil is an Addr
	// naming the stream.
	LocalAddr, RemoteAddr net.Addr
}

// Conn is a net.Conn over a Stream. Safe for concurrent use as net.Conn is.
type Conn struct {
	stream   Stream
	abort    func()
	maxFrame int
	local    net.Addr
	remote   net.Addr

	// Reads: the receiving goroutine hands each message to frames; Read
	// takes from pending first.
	rmu     sync.Mutex
	pending []byte
	frames  chan []byte
	// recvDone is closed when the receiving goroutine has returned, after
	// recvErr is set.
	recvDone chan struct{}
	recvErr  error

	// Writes: Write hands each frame to the sending goroutine on sends and
	// waits for its result on sent.
	wmu      sync.Mutex
	sends    chan []byte
	sent     chan error
	sendDone chan struct{}
	// broken is the error every later Write returns once a Send failed or a
	// write deadline left a Send in flight.
	broken error

	readDeadline  deadline
	writeDeadline deadline

	closeOnce sync.Once
	closed    chan struct{}
}

// New returns a Conn over s and starts its goroutines.
func New(s Stream, opts Options) *Conn {
	maxFrame := opts.MaxFrame
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrame
	}
	c := &Conn{
		stream:        s,
		abort:         opts.Abort,
		maxFrame:      maxFrame,
		local:         opts.LocalAddr,
		remote:        opts.RemoteAddr,
		frames:        make(chan []byte, receiveBuffer),
		recvDone:      make(chan struct{}),
		sends:         make(chan []byte),
		sent:          make(chan error, 1),
		sendDone:      make(chan struct{}),
		readDeadline:  makeDeadline(),
		writeDeadline: makeDeadline(),
		closed:        make(chan struct{}),
	}
	if c.local == nil {
		c.local = Addr("stream")
	}
	if c.remote == nil {
		c.remote = Addr("stream")
	}
	go c.receiveLoop()
	go c.sendLoop()
	return c
}

func (c *Conn) receiveLoop() {
	defer close(c.recvDone)
	for {
		data, err := c.stream.Receive()
		if err != nil {
			c.recvErr = err
			return
		}
		if len(data) == 0 {
			continue
		}
		select {
		case c.frames <- data:
		case <-c.closed:
			c.recvErr = net.ErrClosed
			return
		}
	}
}

func (c *Conn) sendLoop() {
	defer close(c.sendDone)
	for {
		select {
		case <-c.closed:
			return
		case frame := <-c.sends:
			// sent has room for this one result: Write takes each result
			// before it hands over the next frame, or never again.
			c.sent <- c.stream.Send(frame)
		}
	}
}

// Read reads the bytes received so far, waiting for the next message when
// there are none.
func (c *Conn) Read(p []byte) (int, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	for len(c.pending) == 0 {
		if c.isClosed() {
			return 0, net.ErrClosed
		}
		if c.readDeadline.expired() {
			return 0, os.ErrDeadlineExceeded
		}
		select {
		case data := <-c.frames:
			c.pending = data
		case <-c.recvDone:
			// What was received before the end is still read first.
			select {
			case data := <-c.frames:
				c.pending = data
				continue
			default:
			}
			if errors.Is(c.recvErr, io.EOF) {
				return 0, io.EOF
			}
			return 0, c.recvErr
		case <-c.readDeadline.wait():
			return 0, os.ErrDeadlineExceeded
		case <-c.closed:
			return 0, net.ErrClosed
		}
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

// Write sends p as messages of at most MaxFrame bytes each. It returns once
// every message is sent, or at the write deadline: a deadline that passes
// while a message is still being sent leaves the stream mid-message, so the
// Conn takes no more writes after it (net.Conn allows that).
func (c *Conn) Write(p []byte) (int, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	written := 0
	for written < len(p) {
		if c.isClosed() {
			return written, net.ErrClosed
		}
		if c.broken != nil {
			return written, c.broken
		}
		if c.writeDeadline.expired() {
			return written, os.ErrDeadlineExceeded
		}
		end := min(written+c.maxFrame, len(p))
		// A copy: the sending goroutine may still hold it after a deadline
		// returns this Write, and p is the caller's again by then.
		frame := append([]byte(nil), p[written:end]...)
		select {
		case c.sends <- frame:
		case <-c.writeDeadline.wait():
			return written, os.ErrDeadlineExceeded
		case <-c.closed:
			return written, net.ErrClosed
		}
		select {
		case err := <-c.sent:
			if err != nil {
				c.broken = err
				return written, err
			}
		case <-c.writeDeadline.wait():
			c.broken = os.ErrDeadlineExceeded
			return written, os.ErrDeadlineExceeded
		case <-c.closed:
			return written, net.ErrClosed
		}
		written = end
	}
	return written, nil
}

// Close ends the Conn: every Read and Write returns net.ErrClosed, and the
// stream is asked to stop (Options.Abort). It does not wait for the stream;
// Wait does. Safe to call more than once.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		close(c.closed)
		if c.abort != nil {
			c.abort()
		}
	})
	return nil
}

// Err is why receiving on the stream ended — the peer's status, io.EOF for
// its clean end — once it has; nil before. After Wait it is final.
func (c *Conn) Err() error {
	select {
	case <-c.recvDone:
		return c.recvErr
	default:
		return nil
	}
}

// Done is closed once Close has been called.
func (c *Conn) Done() <-chan struct{} { return c.closed }

// Wait blocks until the Conn no longer uses the stream: both its goroutines
// have returned. Call Close first, or Wait waits for the stream to end on its
// own.
func (c *Conn) Wait() {
	<-c.recvDone
	<-c.sendDone
}

func (c *Conn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

// LocalAddr implements net.Conn.
func (c *Conn) LocalAddr() net.Addr { return c.local }

// RemoteAddr implements net.Conn.
func (c *Conn) RemoteAddr() net.Addr { return c.remote }

// SetDeadline implements net.Conn.
func (c *Conn) SetDeadline(t time.Time) error {
	c.readDeadline.set(t)
	c.writeDeadline.set(t)
	return nil
}

// SetReadDeadline implements net.Conn.
func (c *Conn) SetReadDeadline(t time.Time) error {
	c.readDeadline.set(t)
	return nil
}

// SetWriteDeadline implements net.Conn.
func (c *Conn) SetWriteDeadline(t time.Time) error {
	c.writeDeadline.set(t)
	return nil
}

// Addr is a net.Addr naming a stream.
type Addr string

// Network implements net.Addr.
func (a Addr) Network() string { return "stream" }

// String implements net.Addr.
func (a Addr) String() string { return string(a) }

// deadline is a settable deadline whose wait channel closes when it passes,
// and is replaced when it is moved: net.Pipe's pipeDeadline.
type deadline struct {
	mu     sync.Mutex
	timer  *time.Timer
	cancel chan struct{}
}

func makeDeadline() deadline { return deadline{cancel: make(chan struct{})} }

// set moves the deadline; the zero time is none.
func (d *deadline) set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil && !d.timer.Stop() {
		<-d.cancel // the timer fired: wait for its close to have happened
	}
	d.timer = nil
	closed := isClosedChan(d.cancel)
	if t.IsZero() {
		if closed {
			d.cancel = make(chan struct{})
		}
		return
	}
	if dur := time.Until(t); dur > 0 {
		if closed {
			d.cancel = make(chan struct{})
		}
		cancel := d.cancel
		d.timer = time.AfterFunc(dur, func() { close(cancel) })
		return
	}
	if !closed {
		close(d.cancel)
	}
}

func (d *deadline) wait() chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cancel
}

func (d *deadline) expired() bool { return isClosedChan(d.wait()) }

func isClosedChan(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
