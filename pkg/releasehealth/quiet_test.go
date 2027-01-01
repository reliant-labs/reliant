package releasehealth

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// Every render records quiet, and quiet sets no threshold: a policy that
// states nothing else still reports the defaults as their source.
func TestQuietAloneLeavesTheThresholdsDefault(t *testing.T) {
	h := release.DefaultReleaseHealth()
	h.Quiet = release.QuietHealthChecks
	th, err := Resolve(Options{Shape: &h})
	if err != nil {
		t.Fatal(err)
	}
	if got := th.Sources[ThresholdWindow]; got != SourceDefault {
		t.Errorf("window source = %q, want %q", got, SourceDefault)
	}
	h.MinRequests = 20
	if th, err = Resolve(Options{Shape: &h}); err != nil {
		t.Fatal(err)
	}
	if got := th.Sources[ThresholdMinRequests]; got != SourceReleaseShape || th.MinRequests != 20 {
		t.Errorf("min_requests = %d from %q, want 20 from %q", th.MinRequests, got, SourceReleaseShape)
	}
}
