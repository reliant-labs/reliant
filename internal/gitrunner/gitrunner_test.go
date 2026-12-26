package gitrunner

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

// Not parallel: the runner is the process's.
func TestNoRunnerRunsNothing(t *testing.T) {
	if err := Git(context.Background(), t.TempDir(), nil, "version").Run(); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("Git without a runner: %v, want ErrNotInstalled", err)
	}
	if err := GH(context.Background(), t.TempDir(), "version").Run(); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("GH without a runner: %v, want ErrNotInstalled", err)
	}

	t.Cleanup(func() { installed.Store(nil) })
	var got []string
	Install(Runner{Git: func(_ context.Context, dir string, env []string, args ...string) *exec.Cmd {
		got = append([]string{dir, env[0]}, args...)
		return &exec.Cmd{}
	}})
	Git(context.Background(), "d", []string{"A=1"}, "status")
	if len(got) != 3 || got[0] != "d" || got[1] != "A=1" || got[2] != "status" {
		t.Errorf("the installed runner got %q", got)
	}
}
