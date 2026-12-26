// Copyright (c) 2026 Reliant Labs

package hotswap

import (
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
)

// ErrStopping is a swap that did not happen because the process was told to
// stop. Nothing changed: the caller goes on stopping. Without it the signal
// would be lost, as it is this image's, and the next one would serve on.
var ErrStopping = errors.New("hotswap: the process was told to stop")

// stops are the signals that stop the process, SIGINT and SIGTERM. Each goes
// to both channels: listener is read by who shuts down, and asked only ever
// looked at, because reading one takes a moment that a swap must not win.
var stops = struct {
	once            sync.Once
	listener, asked chan os.Signal
}{listener: make(chan os.Signal, 2), asked: make(chan os.Signal, 1)}

// StopSignals returns the channel the process's stop signals arrive on, and
// from now on no swap starts once there was one. An image that was swapped in
// listens from [Receive] on: the commands it was handed are its to end.
func StopSignals() chan os.Signal {
	stops.once.Do(func() {
		signal.Notify(stops.asked, syscall.SIGINT, syscall.SIGTERM)
		signal.Notify(stops.listener, syscall.SIGINT, syscall.SIGTERM)
	})
	return stops.listener
}

// StopAsked reports whether the process was told to stop.
func StopAsked() bool { return len(stops.asked) > 0 }

// AwaitNoSwap returns once no swap can take the commands of a process that was
// told to stop (StopAsked): one that had begun has given them back, and no
// other gets as far as its exec. Before that they are not this image's to end.
func AwaitNoSwap() {
	owners.mu.Lock() // a swap holds it until its exec has failed
	defer owners.mu.Unlock()
}
