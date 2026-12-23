package obsbackend

// Release skew over the control plane: which releases the callers of an env's
// services still run. The figures are the control plane's
// ObservabilityService GetReleaseSkew, read from the release handshake forge's
// serverkit records on every server span (forge.client_release,
// forge.release, forge.release.skew; services/release-handshake), weighted
// for tail sampling, and joined to the env's promotion ledger for the release
// in force and how far behind each caller is. forge never recomputes a
// figure. The wire shapes are declared locally (protojson: camelCase, an
// int64 as a string); the field names are those of control-plane
// proto/services/observability/v1 (GetReleaseSkewResponse).

import (
	"context"
	"encoding/json"
	"time"
)

const procGetReleaseSkew = "controlplane.v1.ObservabilityService/GetReleaseSkew"

// MaxReleaseSkewRange is the longest range GetReleaseSkew reads.
const MaxReleaseSkewRange = 7 * 24 * time.Hour

// ReleaseSkewRequest is one `forge obs skew` read.
type ReleaseSkewRequest struct {
	Range Range
	// Services narrows the read to these service.name values; empty is
	// every service.
	Services []string
}

// ReleaseSkew is GetReleaseSkewResponse: one env's callers by the release
// they run, and the release each service answered with. Request counts are
// estimates (weighted, tail-sampled spans); sessions are distinct browser
// session ids, 0 when browser telemetry is off.
type ReleaseSkew struct {
	// From and To are the window the control plane read.
	From time.Time `json:"-"`
	To   time.Time `json:"-"`
	// LiveRelease is the release of the env's current promotion; "" when
	// the ledger records none.
	LiveRelease string     `json:"live_release,omitempty"`
	LiveSince   *time.Time `json:"live_since,omitempty"`
	// Requests is every request a forge service classified in the window;
	// UnattributedRequests those whose caller named no release (an older
	// runtime, curl, another service), never counted as skewed.
	Requests             float64 `json:"requests"`
	UnattributedRequests float64 `json:"unattributed_requests"`
	// MismatchRate is (skewed + outdated) over the requests whose caller
	// named a release.
	MismatchRate float64 `json:"mismatch_rate"`
	// Truncated is true when the control plane saw more releases than it
	// listed (100 clients, 200 backend rows).
	Truncated bool                 `json:"truncated"`
	Clients   []ClientReleaseSkew  `json:"clients"`
	Backends  []BackendReleaseSkew `json:"backends"`
}

// ClientReleaseSkew is one release the callers ran in the window.
type ClientReleaseSkew struct {
	Release string `json:"release"`
	// Live is true for the env's current release.
	Live bool `json:"live"`
	// ReleasesBehind is how many releases the env was promoted to since this
	// one was last live: 0 for the live release. Absent when the ledger never
	// promoted it to the env (or it is older than the promotions read).
	ReleasesBehind *int    `json:"releases_behind,omitempty"`
	Sessions       int64   `json:"sessions"`
	Requests       float64 `json:"requests"`
	// Share is Requests over the requests whose caller named a release.
	Share float64 `json:"share"`
	// SkewedRequests reached a service running another release;
	// OutdatedRequests were refused as older than the service's floor
	// (client_outdated, skew.min_client_release).
	SkewedRequests   float64   `json:"skewed_requests"`
	OutdatedRequests float64   `json:"outdated_requests"`
	MismatchRate     float64   `json:"mismatch_rate"`
	FirstSeen        time.Time `json:"first_seen"`
	LastSeen         time.Time `json:"last_seen"`
}

// BackendReleaseSkew is one release one service answered with.
type BackendReleaseSkew struct {
	Service  string  `json:"service"`
	Release  string  `json:"release"`
	Requests float64 `json:"requests"`
	// Current is true for each service's most recently seen release: the
	// one in force when the window ended.
	Current  bool      `json:"current"`
	LastSeen time.Time `json:"last_seen"`
}

type wireReleaseSkew struct {
	Range       *wireTimeRange `json:"range"`
	LiveRelease string         `json:"liveRelease"`
	LiveSince   *time.Time     `json:"liveSince"`
	Clients     []struct {
		Release          string      `json:"release"`
		Sessions         json.Number `json:"sessions"`
		Requests         float64     `json:"requests"`
		Share            float64     `json:"share"`
		SkewedRequests   float64     `json:"skewedRequests"`
		OutdatedRequests float64     `json:"outdatedRequests"`
		MismatchRate     float64     `json:"mismatchRate"`
		FirstSeen        time.Time   `json:"firstSeen"`
		LastSeen         time.Time   `json:"lastSeen"`
		Live             bool        `json:"live"`
		ReleasesBehind   *int        `json:"releasesBehind"`
	} `json:"clients"`
	Backends []struct {
		Service  string    `json:"service"`
		Release  string    `json:"release"`
		Requests float64   `json:"requests"`
		LastSeen time.Time `json:"lastSeen"`
	} `json:"backends"`
	Requests             float64 `json:"requests"`
	UnattributedRequests float64 `json:"unattributedRequests"`
	MismatchRate         float64 `json:"mismatchRate"`
	Truncated            bool    `json:"truncated"`
}

// ReleaseSkew reads which releases the callers of c's env run over
// req.Range. It is about the env's callers as a whole: the control plane
// reads every dev instance of a hosted-dev env together, so an instance
// narrowing does not apply. A control plane that does not serve it answers
// Unimplemented, reported as exit 2: nothing was read.
func (c Cloud) ReleaseSkew(ctx context.Context, req ReleaseSkewRequest) (ReleaseSkew, error) {
	if req.Range.To.Sub(req.Range.From) > MaxReleaseSkewRange {
		return ReleaseSkew{}, Wrong("the range is longer than the 7 days the control plane reads release skew over")
	}
	scope := wireScope{
		OrgID: c.OrgID, Services: req.Services,
		TimeRange: wireTimeRange{Start: req.Range.From.UTC(), End: req.Range.To.UTC()},
	}
	if c.EnvID != "" {
		scope.EnvIDs = []string{c.EnvID}
	}
	var w wireReleaseSkew
	if err := c.callEnvWide(ctx, procGetReleaseSkew, map[string]any{"scope": scope}, &w); err != nil {
		return ReleaseSkew{}, notServed(err, "release skew", "ObservabilityService/GetReleaseSkew")
	}
	out := ReleaseSkew{
		From: req.Range.From.UTC(), To: req.Range.To.UTC(),
		LiveRelease: w.LiveRelease, Requests: w.Requests, UnattributedRequests: w.UnattributedRequests,
		MismatchRate: w.MismatchRate, Truncated: w.Truncated,
		Clients: []ClientReleaseSkew{}, Backends: []BackendReleaseSkew{},
	}
	if w.Range != nil && !w.Range.Start.IsZero() && w.Range.End.After(w.Range.Start) {
		out.From, out.To = w.Range.Start.UTC(), w.Range.End.UTC()
	}
	if w.LiveRelease != "" && w.LiveSince != nil && !w.LiveSince.IsZero() {
		t := w.LiveSince.UTC()
		out.LiveSince = &t
	}
	for _, r := range w.Clients {
		sessions, _ := r.Sessions.Int64()
		out.Clients = append(out.Clients, ClientReleaseSkew{
			Release: r.Release, Live: r.Live, ReleasesBehind: r.ReleasesBehind, Sessions: sessions,
			Requests: r.Requests, Share: r.Share, SkewedRequests: r.SkewedRequests, OutdatedRequests: r.OutdatedRequests,
			MismatchRate: r.MismatchRate, FirstSeen: r.FirstSeen.UTC(), LastSeen: r.LastSeen.UTC(),
		})
	}
	// The control plane lists each service's rows most recently seen first:
	// the first is the release in force.
	seen := map[string]bool{}
	for _, r := range w.Backends {
		out.Backends = append(out.Backends, BackendReleaseSkew{
			Service: r.Service, Release: r.Release, Requests: r.Requests, Current: !seen[r.Service], LastSeen: r.LastSeen.UTC(),
		})
		seen[r.Service] = true
	}
	return out, nil
}
