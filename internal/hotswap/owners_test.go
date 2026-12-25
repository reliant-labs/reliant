// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package hotswap

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

type fakeOwner struct {
	canTake   []bool
	takenBack int
}

func (o *fakeOwner) HandOff(canTake bool) ([]Process, func()) {
	o.canTake = append(o.canTake, canTake)
	return nil, func() { o.takenBack++ }
}

// What the next image takes: everything at an update; at a revert only what
// the previous binary said it takes, and nothing when it wrote no handoff. A
// failed exec gives everything back.
func TestSwapOffersOnlyWhatTheNextImageTakes(t *testing.T) {
	for name, tc := range map[string]struct {
		exec    func(string, []string, []string) error
		version int
		kinds   []string
		want    bool
	}{
		"an update":                            {exec: SwapExec, want: true},
		"a revert to a binary that takes them": {exec: RevertExec, version: Version, kinds: []string{KindBackground}, want: true},
		"a revert to one that takes others":    {exec: RevertExec, version: Version, kinds: []string{"other"}},
		"a revert to one with no handoff":      {exec: RevertExec},
	} {
		t.Run(name, func(t *testing.T) {
			inherited.version, inherited.kinds = tc.version, tc.kinds
			o := &fakeOwner{}
			SetOwner(KindBackground, o)
			t.Cleanup(func() {
				inherited.version, inherited.kinds = 0, nil
				owners.byKind = nil
			})
			require.ErrorIs(t, tc.exec("/nonexistent/reliant", []string{"reliant"}, nil), os.ErrNotExist)
			require.Equal(t, []bool{tc.want}, o.canTake)
			require.Equal(t, 1, o.takenBack)
		})
	}
}

// A revert can come while an owner is taking the previous image's processes.
// One it took is handed over once, by the owner, and one it ended not at all:
// a closed descriptor would fail the exec, and with it the revert.
func TestSwapPassesOnOnlyWhatNobodyTook(t *testing.T) {
	file := func() map[string]*os.File {
		r, w, err := os.Pipe()
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = r.Close(), w.Close() })
		return map[string]*os.File{"f": r}
	}
	untouched := Process{Kind: KindTerminal, ID: "untouched", Files: file()}
	taken := Process{Kind: KindTerminal, ID: "taken", Files: file()}
	ended := Process{Kind: KindTerminal, ID: "ended", Files: file()}
	closeAll(ended.Files)
	sameID := Process{Kind: KindBackground, ID: "taken", Files: file()}

	left := untaken([]Process{untouched, taken, ended, sameID}, []Process{taken})
	require.Equal(t, []Process{untouched, sameID}, left)
}

// Taking the inherited processes and becoming their owner is one step for a
// swap: it cannot start in between, and then finds each of them once.
func TestTakingOverIsOneStepForASwap(t *testing.T) {
	inherited.handoff = &Handoff{Processes: []Process{{Kind: KindCall, ID: "mine"}, {Kind: KindBackground, ID: "not mine"}}}
	t.Cleanup(func() { inherited.handoff, owners.byKind = nil, nil })
	o := &fakeOwner{}
	TakeAs(KindCall, o, func(procs []Process) {
		require.Equal(t, []Process{{Kind: KindCall, ID: "mine"}}, procs)
		if owners.mu.TryLock() {
			owners.mu.Unlock()
			t.Error("a swap could start while the processes are with nobody")
		}
	})
	require.Equal(t, []Process{{Kind: KindBackground, ID: "not mine"}}, Remaining())
	require.ErrorIs(t, RevertExec("/nonexistent/reliant", []string{"reliant"}, nil), os.ErrNotExist)
	require.Len(t, o.canTake, 1, "the new owner is asked")
}
