package releasetimeline

import (
	"context"
	"time"
)

// Source supplies the ledger data for one environment. Local (the machine
// ledger) and Cloud (a control plane) implement it, so the verbs assemble a
// timeline the same way whichever backs the environment. since bounds how far
// back a remote source pages (zero: as far as its cap); the machine ledger is
// always read whole.
//
//forge:contract
type Source interface {
	Load(ctx context.Context, env string, since time.Time) (Data, error)
	// LoadLive reads at least what Timeline.At needs to name the release live
	// in env at at, and whether it had settled. A remote source reads no more
	// than that, so nothing else of the timeline is to be read from its Data.
	LoadLive(ctx context.Context, env string, at time.Time) (Data, error)
}
