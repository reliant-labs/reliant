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

// stashingOwner hands over one process that has printed output.
type stashingOwner struct {
	output []byte
	back   []byte // what it was given back with
}

func (o *stashingOwner) HandOff(bool) ([]Process, func()) {
	p := Process{Kind: KindCall, ID: "printed", Files: map[string]*os.File{}}
	p.Stash("output", o.output)
	return []Process{p}, func() { o.back, _ = p.ReadStash("output") }
}

// Output that cannot be written down stops an update before the next owner is
// asked, which would end what cannot cross, and comes back whole. It does not
// stop a revert.
func TestAnUpdateIsNotMadeWithoutTheOutput(t *testing.T) {
	inherited.version, inherited.kinds = Version, kinds
	t.Cleanup(func() {
		inherited.version, inherited.kinds = 0, nil
		owners.byKind = nil
	})
	before := hotswaptest.OpenStashes()
	for name, tc := range map[string]struct {
		exec  func(string, []string, []string) error
		want  error
		asked int
	}{
		"an update": {exec: SwapExec, want: ErrNotHandedOver},
		"a revert":  {exec: RevertExec, want: os.ErrNotExist, asked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			printed, next := &stashingOwner{output: make([]byte, 100_000)}, &fakeOwner{}
			SetOwner(KindCall, printed)
			SetOwner(KindBackground, next)
			lift := hotswaptest.LimitFileSize(t, 20_000)
			err := tc.exec("/nonexistent/reliant", []string{"reliant"}, nil)
			lift()
			require.ErrorIs(t, err, tc.want)
			require.Len(t, next.canTake, tc.asked)
			require.Equal(t, printed.output, printed.back)
			require.LessOrEqual(t, hotswaptest.OpenStashes(), before)
		})
	}
}

// The same when it is the handoff itself that cannot be written down, and for a
// process nobody has taken yet.
func TestAnUpdateIsNotMadeWithoutTheHandoff(t *testing.T) {
	t.Cleanup(func() { inherited.handoff, owners.byKind = nil, nil })
	o := &fakeOwner{}
	SetOwner(KindBackground, o)
	lift := hotswaptest.LimitFileSize(t, 1)
	defer lift()
	err := SwapExec("/nonexistent/reliant", []string{"reliant"}, nil)
	require.ErrorIs(t, err, ErrNotHandedOver)
	require.ErrorIs(t, err, unix.EFBIG)
	require.Equal(t, 1, o.takenBack)

	p := Process{Kind: KindCall, ID: "nobody's", Files: map[string]*os.File{}}
	p.Stash("output", []byte("printed"))
	lift()
	Return([]Process{p})
	require.ErrorIs(t, SwapExec("/nonexistent/reliant", []string{"reliant"}, nil), ErrNotHandedOver)
	left := Take(KindCall)
	require.Len(t, left, 1)
	got, err := left[0].ReadStash("output")
	require.NoError(t, err)
	require.Equal(t, "printed", string(got))
}
