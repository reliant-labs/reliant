// Copyright (c) 2025 Reliant Labs
package testdocker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The helper reads no repository files, so this subprocess test also runs
// under -short. Both Docker stages must share a bounded shutdown deadline.
func TestSignalCleanupDeadline(t *testing.T) {
	if os.Getenv("TESTDOCKER_SIGNAL_HELPER") == "1" {
		// The fake Docker stage releases this FIFO only after writing its
		// marker. Cancel the shared shutdown context then, not on a timer
		// that also measures subprocess startup and scheduling.
		ready, err := os.OpenFile(os.Getenv("TESTDOCKER_READY"), os.O_RDWR, 0)
		if err != nil {
			panic(err)
		}
		defer ready.Close()
		removeOwnOnSignal("deadline", func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				var b [1]byte
				if _, err := ready.Read(b[:]); err != nil {
					panic(err)
				}
				cancel()
			}()
			return ctx, cancel
		})
		if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			panic(err)
		}
		select {}
	}
	if runtime.GOOS != "linux" || ownerLabels() == nil {
		t.Skip("signal cleanup requires Linux process ownership")
	}
	for _, stage := range []string{"ps", "rm"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			marker := filepath.Join(dir, "called")
			ready := filepath.Join(dir, "ready")
			if err := syscall.Mkfifo(ready, 0600); err != nil {
				t.Fatal(err)
			}
			script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = %q ]; then\n  printf 'blocked' > %q\n  printf 'x' > %q\n  exec sleep 60\nfi\nprintf 'container-id\\n'\n", stage, marker, ready)
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			// This is only a hang watchdog, not a shutdown timing assertion.
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "-test.run=^TestSignalCleanupDeadline$")
			cmd.WaitDelay = time.Second
			cmd.Env = append(os.Environ(), "TESTDOCKER_SIGNAL_HELPER=1", "TESTDOCKER_READY="+ready, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("signal cleanup exceeded deadline: %v\n%s", ctx.Err(), out)
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 128+int(syscall.SIGTERM) {
				t.Fatalf("exit = %v; want SIGTERM exit code\n%s", err, out)
			}
			if got, err := os.ReadFile(marker); err != nil || string(got) != "blocked" {
				t.Fatalf("fake docker %s did not block: %q, %v", stage, got, err)
			}
		})
	}
}

func TestParseStatStart(t *testing.T) {
	// Fields 3..21 then starttime (22) = 987654, then the rest.
	tail := " S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 987654 19 20\n"
	for _, tc := range []struct{ name, stat, want string }{
		{"plain", "4242 (go)" + tail, "987654"},
		{"comm with spaces", "4242 (my test bin)" + tail, "987654"},
		{"comm with a paren", "4242 (a) b (c))" + tail, "987654"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseStatStart(tc.stat)
			if err != nil || got != tc.want {
				t.Fatalf("parseStatStart(%q) = %q, %v; want %q", tc.stat, got, err, tc.want)
			}
		})
	}
	for _, bad := range []string{"", "4242 no paren S 1 2", "4242 (go) S 1 2 3"} {
		if got, err := parseStatStart(bad); err == nil {
			t.Errorf("parseStatStart(%q) = %q, want an error", bad, got)
		}
	}
}

// TestLabelsNameThisProcess: on Linux the flags carry the three owner labels
// in the shared contract's formats; elsewhere only the suite label.
func TestLabelsNameThisProcess(t *testing.T) {
	got := map[string]string{}
	f := Labels("dashsql")
	for i := 0; i < len(f); i += 2 {
		if f[i] != "--label" {
			t.Fatalf("flag %d = %q, want --label: %q", i, f[i], f)
		}
		k, v, _ := strings.Cut(f[i+1], "=")
		got[k] = v
	}
	if got[LabelTest] != "dashsql" {
		t.Fatalf("%s = %q, want dashsql", LabelTest, got[LabelTest])
	}
	if runtime.GOOS != "linux" {
		if len(got) != 1 {
			t.Fatalf("off Linux the owner labels are omitted, got %v", got)
		}
		return
	}
	if got[LabelOwnerPID] != strconv.Itoa(os.Getpid()) {
		t.Errorf("%s = %q, want %d", LabelOwnerPID, got[LabelOwnerPID], os.Getpid())
	}
	boot, ns, ok := strings.Cut(got[LabelOwnerHost], "/")
	if !ok || len(boot) != 36 || !strings.HasPrefix(ns, "pid:[") {
		t.Errorf("%s = %q, want <boot_id>/pid:[<inode>]", LabelOwnerHost, got[LabelOwnerHost])
	}
	if n, err := strconv.ParseUint(got[LabelOwnerStart], 10, 64); err != nil || n == 0 {
		t.Errorf("%s = %q, want a start time in clock ticks", LabelOwnerStart, got[LabelOwnerStart])
	}
}
