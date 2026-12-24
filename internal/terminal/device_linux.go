// Copyright (c) 2026 Reliant Labs
//go:build linux

package terminal

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/unix"
)

// stoppableReads: a read of the terminal can be stopped without losing a
// byte, which is what a handoff to the next daemon image needs.
const stoppableReads = true

// master is a PTY's master side, non-blocking, so a deadline ends a read or a
// write that waits. The daemon holds no slave: the shell has its own.
type master struct{ *os.File }

// newDevice takes p's master over once the shell has started on its slave, and
// closes p.
//
// A descriptor of its own, because p's cannot be used: os.File.Fd, which
// opening a PTY calls, makes a file blocking for good.
func newDevice(p pty.Pty) (device, error) {
	upty, ok := p.(pty.UnixPty)
	if !ok {
		return nil, errors.New("the terminal is not a Unix PTY")
	}
	fd, dupErr := -1, error(nil)
	if err := upty.Control(func(raw uintptr) {
		fd, dupErr = unix.FcntlInt(raw, unix.F_DUPFD_CLOEXEC, 3)
	}); err != nil {
		return nil, err
	}
	if dupErr != nil {
		return nil, os.NewSyscallError("fcntl", dupErr)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, os.NewSyscallError("fcntl", err)
	}
	if err := p.Close(); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("close the PTY: %w", err)
	}
	return &master{os.NewFile(uintptr(fd), "/dev/ptmx")}, nil
}

func (d *master) file() *os.File { return d.File }

// inheritedDevice is a session's terminal from the previous daemon image,
// which hotswap.Restore made non-blocking and close-on-exec again.
func inheritedDevice(f *os.File) (device, error) {
	if f == nil {
		return nil, errors.New("it was handed over without its terminal")
	}
	return &master{f}, nil
}

// Resize sets the window size, which signals the foreground program when it
// changes.
func (d *master) Resize(cols, rows int) error {
	conn, err := d.SyscallConn()
	if err != nil {
		return err
	}
	var ctlErr error
	if err := conn.Control(func(fd uintptr) {
		ctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(cols), Row: uint16(rows)})
	}); err != nil {
		return err
	}
	return ctlErr
}

// shellExited has nothing to close: the slave went with the shell.
func (d *master) shellExited() {}

// endOfOutput reports whether a read's err says that no process has the
// terminal open any more.
func endOfOutput(err error) bool { return errors.Is(err, syscall.EIO) }
