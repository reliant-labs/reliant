package migratekit

import (
	"errors"
	"testing"
)

// ForceStopped's policy, over every state it can read: only a schema dirty at
// exactly stoppedAt steps back, and only to an embedded version below it.
func TestCheckStoppedRefusesAllButAStepBackFromTheStoppedVersion(t *testing.T) {
	source := sourceSet{{Version: 1}, {Version: 2}, {Version: 4}, {Version: 5}}
	dirtyAt5 := State{Version: 5, Dirty: true, Applied: true}
	for _, tc := range []struct {
		name               string
		st                 State
		stoppedAt, version uint
		want               ForceRefusal // "" means allowed
	}{
		{"steps back one", dirtyAt5, 5, 4, ""},
		{"steps back several", dirtyAt5, 5, 1, ""},
		{"nothing applied", State{}, 5, 4, ForceNotDirty},
		{"clean at the stopped version", State{Version: 5, Applied: true}, 5, 4, ForceNotDirty},
		{"clean past it, after another repair and a deploy", State{Version: 6, Applied: true}, 5, 4, ForceNotDirty},
		{"stopped at another version", State{Version: 6, Dirty: true, Applied: true}, 5, 4, ForceStoppedElsewhere},
		{"to the stopped version itself", dirtyAt5, 5, 5, ForceNotBelow},
		{"past it", dirtyAt5, 5, 6, ForceNotBelow},
		{"to a version not embedded", dirtyAt5, 5, 3, ForceNotEmbedded},
		{"to zero, embedded by none", dirtyAt5, 5, 0, ForceNotEmbedded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkStopped(source, tc.st, tc.stoppedAt, tc.version)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("checkStopped = %v; want allowed", err)
				}
				return
			}
			var refused *ForceRefusedError
			if !errors.As(err, &refused) || refused.Reason != tc.want {
				t.Fatalf("checkStopped = %v; want a %s refusal", err, tc.want)
			}
			if refused.State != tc.st || refused.StoppedAt != tc.stoppedAt || refused.Version != tc.version {
				t.Errorf("refusal carries %+v; want the state read and the request", refused)
			}
			if refused.Error() == "" {
				t.Error("refusal has no message")
			}
		})
	}
}
