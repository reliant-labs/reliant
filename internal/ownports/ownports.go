// Copyright (c) 2026 Reliant Labs

// Package ownports records the TCP ports this process listens on, so a
// daemon can refuse to forward anything to them. A self-hosted machine's
// preview tunnel (internal/previewtunnel) reaches whatever listens on its
// loopback; the daemon's own listeners — the OAuth helper that starts
// browsers and hands back authorization codes, a provider's OAuth callback,
// the server-mode RPC port — must never be among what a preview link
// reaches. Each of them registers here while it is bound (Track), and the
// forwarder asks Held.
package ownports

import (
	"net"
	"sync"
)

var (
	mu   sync.Mutex
	held = map[int]int{}
)

// Track records ln's TCP port as this process's until ln is closed, and
// returns ln wrapped so that its Close releases it. A listener that is not
// TCP is returned unchanged.
func Track(ln net.Listener) net.Listener {
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port == 0 {
		return ln
	}
	mu.Lock()
	held[addr.Port]++
	mu.Unlock()
	return &tracked{Listener: ln, port: addr.Port}
}

// Held reports whether this process listens on port.
func Held(port int) bool {
	mu.Lock()
	defer mu.Unlock()
	return held[port] > 0
}

type tracked struct {
	net.Listener
	port int
	once sync.Once
}

func (t *tracked) Close() error {
	t.once.Do(func() {
		mu.Lock()
		if held[t.port]--; held[t.port] <= 0 {
			delete(held, t.port)
		}
		mu.Unlock()
	})
	return t.Listener.Close()
}
