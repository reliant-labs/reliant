package cli

import (
	"testing"
	"time"
)

func TestCheckWaitNext(t *testing.T) {
	now := obsNow
	far := now.Add(time.Hour) // a deadline that cuts nothing
	at := func(d time.Duration) time.Time { return now.Add(d) }
	for _, tc := range []struct {
		name string
		w    checkWait
		want time.Duration // the sleep; ok is false when want < 0
	}{
		{"no instant: the ordinary interval", checkWait{deadline: far}, time.Minute},
		{"the window's end is sooner", checkWait{ends: at(40 * time.Second), deadline: far}, 45 * time.Second},
		{"the window's end is further", checkWait{ends: at(10 * time.Minute), deadline: far}, time.Minute},
		{"the window's end is close: the floor", checkWait{ends: at(-3 * time.Second), deadline: far}, 5 * time.Second},
		{"the window's end plus its margin is now: the ordinary interval", checkWait{ends: at(-5 * time.Second), deadline: far}, time.Minute},
		{"the window's end is past: the ordinary interval", checkWait{ends: at(-time.Minute), deadline: far}, time.Minute},
		{"the early pass opens sooner", checkWait{earlyPass: 8 * time.Minute, earlyFrom: at(-7*time.Minute - 40*time.Second), ends: at(7 * time.Minute), deadline: far}, 20 * time.Second},
		{"the early pass opens further", checkWait{earlyPass: 8 * time.Minute, earlyFrom: at(-time.Minute), ends: at(14 * time.Minute), deadline: far}, time.Minute},
		{"the early pass could apply: 30s", checkWait{earlyPass: 8 * time.Minute, earlyFrom: at(-9 * time.Minute), ends: at(6 * time.Minute), deadline: far}, 30 * time.Second},
		{"the early pass opens now: 30s", checkWait{earlyPass: 8 * time.Minute, earlyFrom: at(-8 * time.Minute), ends: at(7 * time.Minute), deadline: far}, 30 * time.Second},
		{"the early pass could apply, the window ends sooner", checkWait{earlyPass: 8 * time.Minute, earlyFrom: at(-15 * time.Minute), ends: at(5 * time.Second), deadline: far}, 10 * time.Second},
		{"the early pass with no window start could apply", checkWait{earlyPass: 8 * time.Minute, deadline: far}, 30 * time.Second},
		{"unshipped: no instant applies", checkWait{unshipped: true, earlyPass: 8 * time.Minute, earlyFrom: at(-9 * time.Minute), ends: at(10 * time.Second), deadline: far}, time.Minute},
		{"the final read is cut to 10s before the deadline", checkWait{deadline: at(40 * time.Second)}, 30 * time.Second},
		{"the final read beats the window's end", checkWait{ends: at(28 * time.Second), deadline: at(40 * time.Second)}, 30 * time.Second},
		{"the final read is under the floor", checkWait{deadline: at(12 * time.Second)}, 2 * time.Second},
		{"the final read is now: no read fits", checkWait{deadline: at(10 * time.Second)}, -1},
		{"the deadline is past: no read fits", checkWait{deadline: at(-time.Second)}, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.w.next(now)
			if tc.want < 0 {
				if ok {
					t.Fatalf("next = %s, want no read", got)
				}
				return
			}
			if !ok || got != tc.want {
				t.Fatalf("next = %s %v, want %s", got, ok, tc.want)
			}
		})
	}
}
