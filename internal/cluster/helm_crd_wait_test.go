package cluster

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeKubectlWait installs a kubectl that fails its first `failures` calls
// with stderrLine and exit 1, then succeeds. It returns a func counting calls.
func fakeKubectlWait(t *testing.T, failures int, stderrLine string) func() int {
	t.Helper()
	requirePOSIXFake(t, "kubectl")
	dir := t.TempDir()
	countPath := filepath.Join(dir, "calls")
	script := "#!/bin/sh\n" +
		"echo x >> " + countPath + "\n" +
		"n=$(wc -l < " + countPath + ")\n" +
		"if [ \"$n\" -le " + strconv.Itoa(failures) + " ]; then echo '" + stderrLine + "' >&2; exit 1; fi\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake kubectl: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		data, _ := os.ReadFile(countPath)
		return strings.Count(string(data), "\n")
	}
}

// TestWaitCRDsEstablished_RetriesWhileStatusIsPending pins the race main CI
// hit: a CRD read before the apiserver gave it a status makes `kubectl wait`
// fail at once with `.status.conditions accessor error`, which must be
// retried rather than failing the install.
func TestWaitCRDsEstablished_RetriesWhileStatusIsPending(t *testing.T) {
	calls := fakeKubectlWait(t, 1,
		".status.conditions accessor error: <nil> is of the type <nil>, expected []interface{}")
	if err := waitCRDsEstablished(context.Background(), "", []string{"a.example.com"}, 30*time.Second); err != nil {
		t.Fatalf("waitCRDsEstablished: %v", err)
	}
	if got := calls(); got != 2 {
		t.Fatalf("kubectl wait calls = %d, want 2 (one pending-status failure, one success)", got)
	}
}

// TestWaitCRDsEstablished_OtherErrorsSurface: a failure that is not the
// pending-status race is returned without retrying.
func TestWaitCRDsEstablished_OtherErrorsSurface(t *testing.T) {
	calls := fakeKubectlWait(t, 1, `Error from server (NotFound): customresourcedefinitions "a.example.com" not found`)
	if err := waitCRDsEstablished(context.Background(), "", []string{"a.example.com"}, 30*time.Second); err == nil {
		t.Fatal("waitCRDsEstablished succeeded; want the NotFound failure")
	}
	if got := calls(); got != 1 {
		t.Fatalf("kubectl wait calls = %d, want 1", got)
	}
}
