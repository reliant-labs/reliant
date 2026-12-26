package cli

// THE SERVING CHECK of `forge obs check`: is the env serving the release that
// was just judged?
//
// A release too quiet to judge by its traffic (reason_code thin_baseline,
// no_request_telemetry or low_traffic) used to end the check with nothing but
// "not proven good", and a quiet site's deploy waited out the whole 15-minute
// after window to learn it (obs_check.go, Report.Unjudgeable). What CAN be
// proven about a quiet release is that it landed: every workload the
// promotion pins is serving its digest, and every hosted static site answers
// through its CDN with the release marker of the release that built it. That
// is the same witness `forge env status` reads (env_status_static_witness.go)
// plus the control plane's rollout for each pinned workload, which the
// snapshot path of env status has no witness for.
//
//	serving      every target was observed serving the release
//	not_serving  a target was observed NOT serving it: a static site serving
//	             another release or answering an error, a workload degraded
//	             or running another digest. The check FAILS (exit 1) with a
//	             release_not_served finding.
//	unverified   something could not be observed (no URL, network, a
//	             rollout still moving, the judged promotion is not the env's
//	             current one). Nothing is concluded; the verdict is unchanged.
//
// The serving check never makes a release PASS: traffic did not prove it
// good, and a gate reading exit 0 must keep meaning that. It turns "not
// proven good" into "not proven good by traffic, and verified live", or into
// a FAIL when the env provably does not serve the release.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// Serving states, the values of obsCheckServing.State and of each target's.
const (
	servingOK         = "serving"
	servingNot        = "not_serving"
	servingUnverified = "unverified"
)

// findingReleaseNotServed is the finding a not_serving check adds. It is not
// one of release.HealthFindings: it is judged by this command, not by the
// release-health rule, and always fails.
const findingReleaseNotServed = "release_not_served"

// obsCheckServing is the document's `serving`.
type obsCheckServing struct {
	// State is serving, not_serving or unverified.
	State string `json:"state"`
	// Release is the release the env was checked for.
	Release string `json:"release,omitempty"`
	// Detail says why, in one line.
	Detail  string                  `json:"detail,omitempty"`
	Targets []obsCheckServingTarget `json:"targets"`
	Queued  *deployQueuedJSON       `json:"queued,omitempty"`
}

// obsCheckServingTarget is one thing that was looked at.
type obsCheckServingTarget struct {
	// Name is the workload, the static site, or the image.
	Name string `json:"name"`
	// Check is how it was looked at: rollout (the control plane's
	// observation of a pinned workload), release_marker (the static site's
	// .well-known/forge-release.json through its CDN), http (a GET of the
	// site's root) or image (the env's running digest, as env status reads
	// it).
	Check string `json:"check"`
	State string `json:"state"`
	// URL is the address requested, for release_marker and http.
	URL string `json:"url,omitempty"`
	// Served is what was observed serving: a release or a digest.
	Served string `json:"served,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// servingCheckFunc checks whether env serves the judged subject. A seam of
// obsDeps: nil (the hosted MCP tools, which have no ledger) skips the check.
type servingCheckFunc func(ctx context.Context, env string, sub releasehealth.Subject) obsCheckServing

// How long --wait keeps re-checking a serving check that is not yet serving
// (a CDN still revalidating, an observation a few seconds old), and how
// often. Past it, the last answer stands.
var (
	obsCheckServingSettle = 2 * time.Minute
	obsCheckServingEvery  = 10 * time.Second
)

// servingQuietCodes are the INCONCLUSIVE reasons that say only "too quiet to
// judge": the ones the serving check is run for.
var servingQuietCodes = []string{releasehealth.ReasonThinBaseline, releasehealth.ReasonNoRequestTelemetry, releasehealth.ReasonLowTraffic}

// settle folds the targets into the check's state and detail.
func (s *obsCheckServing) settle() {
	var bad, unsure, ok []string
	for _, t := range s.Targets {
		line := t.Name + " (" + t.Check + "): " + firstNonEmpty(t.Detail, t.Served, t.State)
		switch t.State {
		case servingNot:
			bad = append(bad, line)
		case servingOK:
			ok = append(ok, line)
		default:
			unsure = append(unsure, line)
		}
	}
	switch {
	case len(bad) > 0:
		s.State = servingNot
		s.Detail = fmt.Sprintf("the env does not serve release %s: %s", s.Release, strings.Join(bad, "; "))
	case len(unsure) > 0:
		s.State = servingUnverified
		s.Detail = "could not verify that the env serves release " + s.Release + ": " + strings.Join(unsure, "; ")
	case len(ok) == 0:
		s.State = servingUnverified
		if s.Detail == "" {
			s.Detail = "nothing to observe: the promotion pins no workload or static site"
		}
	default:
		s.State = servingOK
		s.Detail = fmt.Sprintf("the env serves release %s: %s", s.Release, strings.Join(ok, "; "))
	}
}

// servingUnverifiedOf is a check that could not start.
func servingUnverifiedOf(release, detail string) obsCheckServing {
	return obsCheckServing{State: servingUnverified, Release: release, Detail: detail, Targets: []obsCheckServingTarget{}}
}

// checkServing is the production serving check: the env's current promotion,
// which must be the judged one, observed through the control plane's rollout
// (hosted workloads) and through env status's witnesses (a hosted static
// site's release marker, a cluster's running digests).
func checkServing(ctx context.Context, env string, sub releasehealth.Subject) obsCheckServing {
	projectDir := projectDirForKCL()
	store, err := bindingStoreFor(ctx, projectDir, env)
	if err != nil {
		return servingUnverifiedOf(sub.Release, "read the env's promotion ledger: "+err.Error())
	}
	binding, bound, err := store.Current(ctx, env)
	switch {
	case err != nil:
		return servingUnverifiedOf(sub.Release, "read the env's current promotion: "+err.Error())
	case !bound:
		return servingUnverifiedOf(sub.Release, "the env has no promotion")
	case sub.PromotionID != "" && binding.ID != sub.PromotionID, sub.PromotionID == "" && binding.Release != sub.Release:
		return servingUnverifiedOf(sub.Release, fmt.Sprintf("the env's current promotion is %s (release %s), not the judged one, so it is not expected to serve %s",
			binding.ID, binding.Release, sub.Release))
	}
	out := obsCheckServing{Release: binding.Release, Targets: []obsCheckServingTarget{}}
	opts := envStatusOptions{}.withDefaults()
	_, hosted := store.(*hostedStore)
	var images []imageVerification
	switch {
	case binding.Snapshot != nil:
		images = snapshotStatusImages(ctx, *binding.Snapshot, env, binding.Release, opts)
	case !hosted:
		images, _, _, _ = verifyExternalThenCluster(ctx, projectDir, env, binding.Resolved, opts)
	}
	for _, v := range images {
		if hosted && v.State == imageUnreachable && v.Detail == hostedNoWitnessDetail {
			// A hosted workload: the rollout below is its witness.
			continue
		}
		out.Targets = append(out.Targets, servingTargetOfImage(v))
		if v.State == imageMatch && len(v.Workloads) == 1 && strings.HasPrefix(v.Workloads[0], "https://") {
			// A static site's marker answered: its root must answer too.
			out.Targets = append(out.Targets, checkSiteRoot(ctx, v.Image, v.Workloads[0]))
		}
	}
	if hosted {
		readCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
		rollout, rerr := readDeclaredRollout(readCtx, env, binding.ID)
		cancel()
		if rerr == nil && rollout.Phase == wireRolloutPhaseHeld {
			return servingHeld(env, binding.Release, binding.ID, rollout)
		}
		if rerr != nil {
			out.Targets = append(out.Targets, obsCheckServingTarget{Name: env, Check: "rollout", State: servingUnverified, Detail: "read the rollout: " + rerr.Error()})
		}
		for _, w := range rollout.Workloads {
			if w.PinnedDigest != "" {
				out.Targets = append(out.Targets, servingTargetOfRollout(w))
			}
		}
	}
	out.settle()
	return out
}

// servingHeld explains why a promotion with a hold has no serving targets yet.
func servingHeld(env, release, promotionID string, rollout wireRollout) obsCheckServing {
	queued := (&deployQueuedError{Env: env, Release: release, PromotionID: promotionID, Holds: rollout.Holds}).document()
	out := servingUnverifiedOf(release, fmt.Sprintf("rollout is waiting on %s; see forge env status %s", queued.WaitingOn, env))
	out.Queued = queued
	return out
}

// servingTargetOfImage maps one env-status verdict.
func servingTargetOfImage(v imageVerification) obsCheckServingTarget {
	t := obsCheckServingTarget{Name: v.Image, Check: "image", Served: v.Running, Detail: v.Detail}
	if len(v.Workloads) == 1 && strings.HasPrefix(v.Workloads[0], "https://") {
		t.Check, t.URL = "release_marker", releaseMarkerURL(v.Workloads[0])
	}
	switch v.State {
	case imageMatch:
		t.State = servingOK
	case imageDrift, imageMissing:
		t.State = servingNot
	default:
		t.State = servingUnverified
	}
	return t
}

// servingTargetOfRollout maps one pinned workload of the control plane's
// rollout. Serving the pin (stabilizing, succeeded) is serving: the stability
// window is the platform's watch for a later crash, which the release health
// window covers too. Degraded is not serving; anything still moving, or not
// observed, is unverified.
func servingTargetOfRollout(w wireWorkloadRollout) obsCheckServingTarget {
	t := obsCheckServingTarget{Name: w.Name, Check: "rollout", Served: w.ObservedDigest, Detail: w.Reason}
	switch w.Phase {
	case wireRolloutPhaseStabilizing, wireRolloutPhaseSucceeded:
		if w.ObservedDigest != "" && w.ObservedDigest != w.PinnedDigest {
			t.State = servingNot
			t.Detail = fmt.Sprintf("runs %s, the release pins %s", shortDigest(w.ObservedDigest), shortDigest(w.PinnedDigest))
			return t
		}
		t.State = servingOK
		t.Detail = firstNonEmpty(w.Reason, "serving "+shortDigest(w.PinnedDigest))
	case wireRolloutPhaseDegraded:
		t.State = servingNot
		t.Detail = firstNonEmpty(w.Reason, w.LastError, "degraded")
	default:
		t.State = servingUnverified
		t.Detail = firstNonEmpty(w.Reason, w.LastError, "rollout phase "+rolloutPhaseName(w.Phase))
	}
	return t
}

// siteRootClient is the client of the site-root GET. A var so a test points
// it at its own server.
var siteRootClient = &http.Client{Timeout: 10 * time.Second}

// checkSiteRoot GETs a static site's root through its CDN: a 2xx or 3xx is
// serving, a 4xx or 5xx is not, no answer is unverified.
func checkSiteRoot(ctx context.Context, name, site string) obsCheckServingTarget {
	t := obsCheckServingTarget{Name: name, Check: "http", URL: strings.TrimRight(site, "/") + "/"}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.URL, http.NoBody)
	if err != nil {
		t.State, t.Detail = servingUnverified, err.Error()
		return t
	}
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := siteRootClient.Do(req)
	if err != nil {
		t.State, t.Detail = servingUnverified, "GET "+t.URL+": "+err.Error()
		return t
	}
	_ = resp.Body.Close()
	t.Detail = "GET " + t.URL + " answered " + resp.Status
	if resp.StatusCode < 400 {
		t.State = servingOK
	} else {
		t.State = servingNot
	}
	return t
}

// settleServing runs check, and under --wait runs it again every
// obsCheckServingEvery while it is not serving, for up to
// obsCheckServingSettle and never past deadline: a rollout a few seconds from
// observed, or a CDN still revalidating, is not a verdict.
func settleServing(ctx context.Context, d obsDeps, check servingCheckFunc, env string, sub releasehealth.Subject, wait bool, deadline time.Time) obsCheckServing {
	s := check(ctx, env, sub)
	if !wait {
		return s
	}
	until := d.Now().Add(obsCheckServingSettle)
	if deadline.Before(until) {
		until = deadline
	}
	for s.State != servingOK && s.Queued == nil && d.Now().Add(obsCheckServingEvery).Before(until) {
		fmt.Fprintf(d.Stderr, "checking again that %s serves %s: %s\n", env, sub.Release, s.Detail)
		if obsCheckSleep(ctx, obsCheckServingEvery) != nil {
			break
		}
		s = check(ctx, env, sub)
	}
	return s
}

// applyServing folds a serving check into an INCONCLUSIVE quiet document, and
// returns the error the process exits with: unchanged unless the env
// provably does not serve the release, which FAILS it.
func applyServing(doc *obsCheckDoc, env string, s obsCheckServing, verr error) error {
	doc.Serving = &s
	if s.State != servingNot {
		return verr
	}
	doc.Findings = append(doc.Findings, releasehealth.Finding{
		Code: findingReleaseNotServed, Ref: s.Release, Policy: releasehealth.PolicyFail, Message: s.Detail,
	})
	doc.Verdict = string(releasehealth.Fail)
	doc.Reason, doc.ReasonCode = "", ""
	doc.Suggested = obsout.Suggest(obsout.Command("forge", "env", "status", env), obsout.Command("forge", "obs", "workloads", env))
	return exitCodeError{code: exitWrong, msg: fmt.Sprintf("release %s failed its health check: %s", s.Release, s.Detail)}
}

// servingApplies reports whether a judged document is one the serving check
// is run for: INCONCLUSIVE only for being too quiet, for a promotion.
func servingApplies(doc obsCheckDoc, sub releasehealth.Subject) bool {
	return doc.Verdict == string(releasehealth.Inconclusive) && sub.PromotionID != "" && slices.Contains(servingQuietCodes, doc.ReasonCode)
}
