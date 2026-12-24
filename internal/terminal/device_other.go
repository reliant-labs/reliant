// Copyright (c) 2026 Reliant Labs
//go:build !linux

package terminal

import (
	"errors"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/aymanbagabas/go-pty"
)

// stoppableReads: a read of the terminal ends only with output or with the
// terminal. macOS could poll a PTY's master through kqueue, but the PTY
// library reads it blocking on purpose there (golang/go#22099,
// creack/pty#52), and nothing here has tested the alternative.
const stoppableReads = false

// blockingDevice is a go-pty terminal as it is: the daemon holds both sides,
// and a read cannot be stopped.
type blockingDevice struct {
	pty.Pty
	closing sync.Once
	closed  error
}

func newDevice(p pty.Pty) (device, error) { return &blockingDevice{Pty: p}, nil }

func (*blockingDevice) SetReadDeadline(time.Time) error  { return os.ErrNoDeadline }
func (*blockingDevice) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }

// Close closes it once: go-pty closes a console's handle on every call.
func (d *blockingDevice) Close() error {
	d.closing.Do(func() { d.closed = d.Pty.Close() })
	return d.closed
}

func (*blockingDevice) file() *os.File { return nil }

func inheritedDevice(*os.File) (device, error) {
	return nil, errors.New("terminals do not cross a self-update on this platform")
}

// shellExited closes what keeps a read of the terminal waiting once its shell
// is gone: on macOS the daemon's own slave, after which the master still gives
// the output left in it, and on Windows the console.
func (d *blockingDevice) shellExited() {
	if upty, ok := d.Pty.(pty.UnixPty); ok {
		_ = upty.Slave().Close()
		return
	}
	_ = d.Close()
}

// endOfOutput reports whether a read's err says that no process has the
// terminal open any more.
func endOfOutput(err error) bool { return errors.Is(err, syscall.EIO) }
