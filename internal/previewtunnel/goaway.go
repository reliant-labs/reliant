// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
	"encoding/binary"
	"net"
	"sync"
)

// yamux's frame header (github.com/hashicorp/yamux spec.md): version (1
// byte), type (1), flags (2), stream id (4), length (4), big-endian. Only a
// data frame has a body, of `length` bytes; for the other types the length
// field is a value (a window delta, a ping id, a GoAway code).
const (
	yamuxHeaderSize = 12
	yamuxTypeData   = 0
	yamuxTypeGoAway = 3
)

// WatchGoAway wraps the daemon's end of a tunnel so the daemon learns when
// the gateway sends yamux GoAway — a draining replica asking it to open its
// tunnel elsewhere. yamux records a peer's GoAway but tells only a caller
// that opens a stream, which the daemon (the yamux server) never does, so
// the frames are read as they pass. The returned channel is closed at the
// first GoAway.
func WatchGoAway(conn net.Conn) (net.Conn, <-chan struct{}) {
	w := &goAwayWatcher{Conn: conn, goAway: make(chan struct{})}
	return w, w.goAway
}

type goAwayWatcher struct {
	net.Conn

	// Read is called from yamux's one receive loop, so the parse state is
	// only ever touched by one goroutine at a time; mu documents and
	// enforces that.
	mu       sync.Mutex
	header   [yamuxHeaderSize]byte
	have     int
	bodyLeft uint32

	once   sync.Once
	goAway chan struct{}
}

func (w *goAwayWatcher) Read(p []byte) (int, error) {
	n, err := w.Conn.Read(p)
	if n > 0 {
		w.observe(p[:n])
	}
	return n, err
}

// observe advances the frame parse over b, the next bytes of the stream.
func (w *goAwayWatcher) observe(b []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for len(b) > 0 {
		if w.bodyLeft > 0 {
			skip := min(uint32(len(b)), w.bodyLeft)
			w.bodyLeft -= skip
			b = b[skip:]
			continue
		}
		took := copy(w.header[w.have:], b)
		w.have += took
		b = b[took:]
		if w.have < yamuxHeaderSize {
			return
		}
		w.have = 0
		switch w.header[1] {
		case yamuxTypeData:
			w.bodyLeft = binary.BigEndian.Uint32(w.header[8:12])
		case yamuxTypeGoAway:
			w.once.Do(func() { close(w.goAway) })
		}
	}
}
