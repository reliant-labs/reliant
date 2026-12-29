package cli

// RELEASE ORDER for the release handshake (forge/pkg/serverkit
// ReleaseInterceptor, kcl/render.k _release_env).
//
// A workload's skew.min_client_release names the oldest release a browser
// tab may have loaded and still be answered. Release ids are not orderable
// (a timestamp version, a semver tag and an rc suffix share no scheme), so
// serverkit decides "older" on sequences: the render binds each release it
// names to one through the `release_seqs` option, and the workload is handed
// FORGE_RELEASE_SEQ and FORGE_MIN_CLIENT_RELEASE_SEQ.
//
// THE SEQUENCE IS CUT ORDER: a release's cut time in Unix milliseconds, read
// from the env's release ledger. It is the order rollback floors already use
// (pkg/release floor.go, "WHY CUT ORDER, NOT SEMVER OR LEDGER POSITION"), for
// the same reasons: it is stamped once per release and never changes, so a
// bundle sealed at the cut and the deploy that re-renders it bind the same
// numbers; and it orders a release this env was never promoted to, which a
// floor may well name. One release has one sequence in every env, so a tab's
// x-forge-release-seq means the same thing wherever it lands. Milliseconds
// stay exact in a browser's Number, which the web runtime compares them as.
//
// BEST EFFORT, NEVER A REFUSAL. A ledger that cannot be read, or a floor it
// does not hold, binds nothing for that id: the render still names the floor
// (FORGE_MIN_CLIENT_RELEASE), serverkit logs once that it is not enforcing it,
// and every call is still recorded. The deploy says so on its own output.

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

// releaseSeq is r's place in release order: its cut time in Unix
// milliseconds, or 0 when the ledger recorded none.
func releaseSeq(r release.Release) int64 {
	if r.CreatedAt.IsZero() {
		return 0
	}
	return r.CreatedAt.UnixMilli()
}

// skewFloor is one release a workload declares as its client-release floor.
type skewFloor struct {
	Release string
	// Workloads declaring it, sorted.
	Workloads []string
}

// skewFloorsOf lists the client-release floors entities' workloads declare
// (Workload.skew.min_client_release), one per release, sorted.
func skewFloorsOf(entities *KCLEntities) []skewFloor {
	if entities == nil {
		return nil
	}
	by := map[string][]string{}
	for _, w := range entities.Workloads {
		if w.Skew == nil || w.Skew.MinClientRelease == "" {
			continue
		}
		by[w.Skew.MinClientRelease] = append(by[w.Skew.MinClientRelease], w.Name)
	}
	out := make([]skewFloor, 0, len(by))
	for rel, names := range by {
		sort.Strings(names)
		out = append(out, skewFloor{Release: rel, Workloads: names})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Release < out[j].Release })
	return out
}

// unresolvedFloors are the floors seqs does not order yet.
func unresolvedFloors(floors []skewFloor, seqs map[string]int64) []skewFloor {
	var out []skewFloor
	for _, f := range floors {
		if _, ok := seqs[f.Release]; !ok {
			out = append(out, f)
		}
	}
	return out
}

// releaseSeqs reads the release order of version (when not "") and of every
// floor from releases. An id the ledger does not hold, or holds without a cut
// time, is left out; a ledger that cannot be read binds nothing. Both are
// said on errOut, naming what stays unenforced.
func releaseSeqs(ctx context.Context, releases releaseLedger, version string, floors []skewFloor, errOut io.Writer) map[string]int64 {
	if releases == nil || (version == "" && len(floors) == 0) {
		return nil
	}
	seqs := map[string]int64{}
	if version != "" {
		rel, err := releases.Get(ctx, version)
		if err != nil {
			fmt.Fprintf(errOut, "warning: release order unavailable: read release %s (%s): %v — skew floors are named but not enforced\n",
				version, releases.Location(), err)
			return nil
		}
		if rel != nil {
			if seq := releaseSeq(*rel); seq > 0 {
				seqs[version] = seq
			}
		}
	}
	for _, f := range floors {
		if _, ok := seqs[f.Release]; ok {
			continue
		}
		rel, err := releases.Get(ctx, f.Release)
		var seq int64
		if err == nil && rel != nil {
			seq = releaseSeq(*rel)
		}
		if seq > 0 {
			seqs[f.Release] = seq
			continue
		}
		why := "is not in " + releases.Location()
		if err != nil {
			why = fmt.Sprintf("could not be read from %s: %v", releases.Location(), err)
		}
		fmt.Fprintf(errOut, "warning: skew.min_client_release %s (workload %s) %s — the floor is named but not enforced\n",
			f.Release, strings.Join(f.Workloads, ", "), why)
	}
	return seqs
}

// withReleaseOrder binds the release order of version and of the floors
// entities declare onto ctx (kclrender.WithReleaseSeqs), for a render whose
// declaration the caller has already read. Nothing is bound without a
// release: a render that names none reports no release to order.
func withReleaseOrder(ctx context.Context, releases releaseLedger, version string, entities *KCLEntities, errOut io.Writer) context.Context {
	if version == "" {
		return ctx
	}
	return kclrender.WithReleaseSeqs(ctx, releaseSeqs(ctx, releases, version, skewFloorsOf(entities), errOut))
}

// renderWithReleaseOrder runs render with version's release order bound, and
// once more when the declaration it read names a floor that order does not
// hold yet. Floors are declarations, so only a render names them; rendering
// first with the release alone keeps the common case (no floor) at one
// evaluation. It returns render's result and the ctx it was rendered under.
func renderWithReleaseOrder[T any](ctx context.Context, releases releaseLedger, version string, errOut io.Writer,
	render func(context.Context) (T, *KCLEntities, error)) (T, context.Context, error) {
	if version == "" || releases == nil {
		out, _, err := render(ctx)
		return out, ctx, err
	}
	ctx = kclrender.WithReleaseSeqs(ctx, releaseSeqs(ctx, releases, version, nil, errOut))
	out, entities, err := render(ctx)
	if err != nil {
		return out, ctx, err
	}
	floors := unresolvedFloors(skewFloorsOf(entities), kclrender.ReleaseSeqs(ctx))
	if len(floors) == 0 {
		return out, ctx, nil
	}
	more := releaseSeqs(ctx, releases, "", floors, errOut)
	if len(more) == 0 {
		return out, ctx, nil
	}
	ctx = kclrender.WithReleaseSeqs(ctx, more)
	out, _, err = render(ctx)
	return out, ctx, err
}
