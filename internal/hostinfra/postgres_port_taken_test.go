package hostinfra

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A port free when embedded-postgres checked it can be taken while initdb
// runs; the postmaster then fails to bind and says so only in its server log
// (the logging collector starts first), so Start used to report just
// "pg_ctl: could not start server". It names the collision as ErrPortTaken,
// and the same data directory then starts on another port.
func TestStartPostgres_NamesAPortTakenMidBoot(t *testing.T) {
	if testing.Short() {
		t.Skip("boots a real postgres; runs in full mode")
	}
	peer, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	go func() {
		for {
			c, err := peer.Accept()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
		}
	}()
	port := freeTestPort(t)
	projectDir := t.TempDir()
	spec := Spec{Name: "postgres", Engine: EnginePostgres, Port: port, Database: "app", User: "postgres", Password: rand.Text()}
	t.Cleanup(func() { _ = Stop(projectDir, spec) })

	// Once initdb has written the cluster, take the port with an outbound
	// connection bound to it: after the precheck, before the bind.
	taken := make(chan net.Conn, 1)
	go func() {
		version := filepath.Join(spec.dataDir(projectDir), "data", "PG_VERSION")
		for deadline := time.Now().Add(5 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if _, err := os.Stat(version); err == nil {
				break
			}
		}
		d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}}
		c, _ := d.Dial("tcp", peer.Addr().String())
		taken <- c
	}()
	err = Start(context.Background(), projectDir, spec)
	if c := <-taken; c != nil {
		defer func() { _ = c.Close() }()
	} else {
		t.Skip("could not take the port mid-boot on this machine")
	}
	if !errors.Is(err, ErrPortTaken) {
		t.Fatalf("Start = %v, want ErrPortTaken", err)
	}
	if !strings.Contains(err.Error(), "could not bind") {
		t.Errorf("error does not carry the server's bind failure: %v", err)
	}

	spec.Port = freeTestPort(t)
	if err := Start(context.Background(), projectDir, spec); err != nil {
		t.Fatalf("restart on a fresh port: %v", err)
	}
}

func TestServerBindFailure_ReadsOnlyThisBoot(t *testing.T) {
	log := filepath.Join(t.TempDir(), "postgres.log")
	old := "2026-12-19 LOG:  could not bind IPv4 address \"127.0.0.1\": Address already in use\n"
	boot := "2026-12-19 LOG:  could not bind IPv6 address \"::1\": Address already in use\n2026-12-19 FATAL:  could not create any TCP/IP sockets\n"
	if err := os.WriteFile(log, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := serverBindFailure(log, int64(len(old))); got != "" {
		t.Errorf("an earlier boot's line counted: %q", got)
	}
	if err := os.WriteFile(log, []byte(old+boot), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := serverBindFailure(log, int64(len(old))), `could not bind IPv6 address "::1": Address already in use`; got != want {
		t.Errorf("serverBindFailure = %q, want %q", got, want)
	}
}

func freeTestPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}
