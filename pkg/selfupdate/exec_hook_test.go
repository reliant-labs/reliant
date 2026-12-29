//go:build unix

package selfupdate

import (
	"errors"
	"fmt"
	"slices"
	"syscall"
	"testing"
)

// The hook is what execs, at the swap and at a revert alike: New and Boot
// both go through execWith.
func TestExecHook(t *testing.T) {
	failed := errors.New("exec format error")
	for _, tc := range []struct {
		name  string
		errs  []error // one per call, in order
		want  error
		calls int
	}{
		{"its failure is returned", []error{failed}, failed, 1},
		{"a busy binary is tried again", []error{fmt.Errorf("handoff: %w", syscall.ETXTBSY), syscall.ETXTBSY, failed}, failed, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			run := execWith(func(path string, argv, env []string) error {
				if path != "/bin/app" || !slices.Equal(argv, []string{"app", "serve"}) || !slices.Equal(env, []string{"A=1"}) {
					t.Errorf("hook got %q %q %q", path, argv, env)
				}
				calls++
				return tc.errs[calls-1]
			})
			if err := run("/bin/app", []string{"app", "serve"}, []string{"A=1"}); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if calls != tc.calls {
				t.Errorf("hook ran %d times, want %d", calls, tc.calls)
			}
		})
	}
}

// Nothing to revert: no swap, or one already confirmed or reverted.
func TestRevertNeedsAnUnconfirmedSwap(t *testing.T) {
	var none *Pending
	for name, p := range map[string]*Pending{"nil": none, "no swap": {}, "settled": {Swapped: true, done: true}} {
		if err := p.Revert("why"); !errors.Is(err, ErrNotPending) {
			t.Errorf("%s: err = %v, want ErrNotPending", name, err)
		}
	}
}
