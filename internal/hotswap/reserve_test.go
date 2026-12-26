// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package hotswap

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/hotswap/hotswaptest"
)

// The reserve serves every Stash it was made for, and the handoff's own, in a
// process that can open nothing more. No command inherits it.
func TestReservedStashesNeedNoDescriptor(t *testing.T) {
	t.Cleanup(ReleaseStashes)
	require.NoError(t, ReserveStashes(2))
	require.Len(t, reserve.files, 3)
	for _, f := range reserve.files {
		fd, err := rawFD(f)
		require.NoError(t, err)
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		require.NoError(t, err)
		require.NotZero(t, flags&unix.FD_CLOEXEC, "a command would inherit it")
	}

	lift := hotswaptest.LimitFiles(t, 0)
	var stashes []*os.File
	for _, data := range []string{"stdout", "stderr"} {
		f, err := Stash([]byte(data))
		require.NoError(t, err)
		stashes = append(stashes, f)
	}
	// The exec is reached: the handoff itself was stored.
	require.ErrorIs(t, SwapExec("/nonexistent/reliant", []string{"reliant"}, nil), os.ErrNotExist)
	_, err := Stash(nil)
	require.ErrorIs(t, err, unix.EMFILE, "the reserve is used up")
	lift()

	for i, want := range []string{"stdout", "stderr"} {
		got, err := ReadStash(stashes[i])
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
}

// A reserve that cannot be made whole keeps no descriptor the process may need
// before the exec, and none at all once it is released.
func TestAReserveLeavesDescriptorsFree(t *testing.T) {
	t.Cleanup(ReleaseStashes)
	for name, tc := range map[string]struct {
		free, kept, left int
		fails            bool
	}{
		"enough":              {free: 19, kept: 3, left: 16},
		"one short":           {free: 18, kept: 2, left: 16, fails: true},
		"no more than spares": {free: 16, left: 16, fails: true},
		"none":                {fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			before := hotswaptest.OpenStashes()
			lift := hotswaptest.LimitFiles(t, tc.free)
			err := ReserveStashes(2)
			left := 0
			for ; left < tc.left; left++ {
				f, err := newStash()
				if err != nil {
					break
				}
				defer f.Close()
			}
			lift()
			require.Equal(t, tc.fails, err != nil, "%v", err)
			require.Equal(t, tc.left, left, "descriptors free after it")
			require.Len(t, reserve.files, tc.kept)
			require.Equal(t, before+tc.kept+left, hotswaptest.OpenStashes())
			ReleaseStashes()
			require.Equal(t, before+left, hotswaptest.OpenStashes())
		})
	}
}
