package deploytarget

import "testing"

func TestHostedPendingText(t *testing.T) {
	if got := hostedPendingText(nil, nil); got != "" {
		t.Errorf("nothing pending = %q, want empty", got)
	}
	got := hostedPendingText([]string{"web", "api"}, map[string]string{"web": "stabilizing"})
	if want := "  readiness: waiting on api (no status reported), web (stabilizing)\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
