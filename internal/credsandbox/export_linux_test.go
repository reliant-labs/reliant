// Copyright (c) 2025 Reliant Labs
//go:build linux

package credsandbox

import (
	"context"
	"testing"
	"time"
)

// LateProbe makes this process's first probe run past limit and then succeed,
// once the returned function is called, which waits for its end. Every later
// probe is a real one.
func LateProbe(t *testing.T, limit time.Duration) (succeed func()) {
	requireSandbox(t)
	first := true // probes run one at a time
	var release <-chan struct{}
	withProbe(t, time.Minute, limit, func(ctx context.Context, self, dir string, p *hostProbe) (error, error) {
		if first {
			first = false
			<-release
			return nil, nil
		}
		return runHelperProbe(ctx, self, dir, p)
	})
	release, open := gate(t)
	return func() {
		open()
		<-lastProbe.removed
		probeLimit = time.Minute // the real one gets the time it needs
	}
}
