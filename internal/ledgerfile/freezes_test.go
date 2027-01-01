package ledgerfile

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

func adhocFreeze(env string, start time.Time, d time.Duration) release.DeployFreeze {
	return release.DeployFreeze{Env: env, StartsAt: start, EndsAt: start.Add(d), Reason: "incident 4411", SetBy: release.Actor{User: "ana"}}
}

func TestFreezesOnAnEmptyLedger(t *testing.T) {
	t.Parallel()
	s := openTest(t)
	if got, err := s.Freezes("prod"); err != nil || len(got) != 0 {
		t.Errorf("Freezes = %v, %v", got, err)
	}
	if id := NewFreezeID(); !strings.HasPrefix(id, "frz-") || id == NewFreezeID() {
		t.Errorf("NewFreezeID = %q, want a unique frz- id", id)
	}
}

// A freeze is recorded with an id and a SetAt, read back per env, and a lift
// joins it by id without rewriting the freeze's own line.
func TestChangeFreezesRecordsAndJoinsLifts(t *testing.T) {
	t.Parallel()
	s := openTest(t)
	start := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	got, err := s.ChangeFreezes("prod", func(existing []release.DeployFreeze) (FreezeChange, error) {
		if len(existing) != 0 {
			t.Errorf("decide saw %d freezes on an empty log", len(existing))
		}
		return FreezeChange{Freezes: []release.DeployFreeze{adhocFreeze("prod", start, 48*time.Hour)}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f := got.Freezes[0]
	if !strings.HasPrefix(f.ID, "frz-") || f.SetAt.IsZero() {
		t.Fatalf("recorded %+v, want an id and a set time", f)
	}
	if other, _ := s.Freezes("staging"); len(other) != 0 {
		t.Errorf("staging sees prod's freeze: %+v", other)
	}

	_, err = s.ChangeFreezes("prod", func(existing []release.DeployFreeze) (FreezeChange, error) {
		return FreezeChange{Lifts: []FreezeLift{{FreezeID: existing[0].ID, DeployFreezeLift: release.DeployFreezeLift{Reason: "resolved", By: release.Actor{User: "bo"}}}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.Freezes("prod")
	if err != nil || len(all) != 1 {
		t.Fatalf("Freezes = %+v, %v", all, err)
	}
	if l := all[0].Lift; l == nil || l.Reason != "resolved" || l.By.User != "bo" || l.At.IsZero() {
		t.Errorf("lift = %+v, want the joined lift with its time", l)
	}
	if !all[0].StartsAt.Equal(start) || all[0].Reason != "incident 4411" {
		t.Errorf("the freeze changed under its lift: %+v", all[0])
	}
}

// A decision's error records nothing, and the log refuses a freeze the model
// refuses (no reason, longer than 31 days) or one of another env.
func TestChangeFreezesRefuses(t *testing.T) {
	t.Parallel()
	s := openTest(t)
	start := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	boom := errors.New("no")
	if _, err := s.ChangeFreezes("prod", func([]release.DeployFreeze) (FreezeChange, error) { return FreezeChange{}, boom }); !errors.Is(err, boom) {
		t.Errorf("decide's error = %v", err)
	}
	for name, f := range map[string]release.DeployFreeze{
		"no reason":   {Env: "prod", StartsAt: start, EndsAt: start.Add(time.Hour)},
		"too long":    adhocFreeze("prod", start, 32*24*time.Hour),
		"another env": adhocFreeze("staging", start, time.Hour),
	} {
		if _, err := s.ChangeFreezes("prod", func([]release.DeployFreeze) (FreezeChange, error) {
			return FreezeChange{Freezes: []release.DeployFreeze{f}}, nil
		}); err == nil {
			t.Errorf("%s: recorded", name)
		}
	}
	if got, _ := s.Freezes("prod"); len(got) != 0 {
		t.Errorf("refused changes left %+v", got)
	}
}
