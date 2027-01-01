package releasetimeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

// The control-plane procedures the timeline reads. Called by name with the
// local JSON structs below, the way cloud.ResolveOrganization does, so forge
// takes no dependency on the control plane's generated types.
//
// Scopes: every DeployService read is authorized by deploy:read; ListActivity
// by obs:read. Ask the credential helper for both.
const (
	procListEnvironments = "controlplane.v1.DeployService/ListEnvironments"
	procListPromotions   = "controlplane.v1.DeployService/ListPromotions"
	procListReleases     = "controlplane.v1.DeployService/ListReleases"
	procListConvergences = "controlplane.v1.DeployService/ListConvergences"
	procCompareReleases  = "controlplane.v1.DeployService/CompareReleases"
	procListActivity     = "controlplane.v1.ActivityService/ListActivity"
	procGetTrace         = "controlplane.v1.ObservabilityService/GetTrace"
	procGetReleaseHealth = "controlplane.v1.ObservabilityService/GetReleaseHealth"
)

// Scopes are the access-token scopes a cloud read needs.
var Scopes = []string{"deploy:read", "obs:read"}

// pageLimit is how many promotions one ListPromotions page asks for.
const pageLimit = 100

// releasePageLimit is how many releases one ListReleases page asks for. A
// release carries its migration file list, commits and artifacts, so one
// request for all of them outgrew the control plane's response cap and every
// timeline lost its directions (2026-12-22).
const releasePageLimit = 100

// maxReleases is how many releases a timeline reads: what the single request
// it used to make was answered with.
const maxReleases = 500

// Caller is the one method the cloud source needs; *cloud.Client satisfies it.
type Caller interface {
	Call(ctx context.Context, procedure string, req, out any) error
}

// Cloud reads a control plane's ledger.
type Cloud struct {
	Client  Caller
	Project string
}

// MaxListReleasesResponseBytes bounds a ListReleases answer read, in place of
// the control-plane client's 8 MiB default. Each release carries its snapshot
// and every artifact: prod's 500 newest measured over 8 MiB (2026-12-02), and
// every ledger read failed. Readers page well below that; this is the margin
// for a page of unusually large releases, and stays a bound.
const MaxListReleasesResponseBytes = 64 << 20

// DeclareListReleasesLimit tells client, when it is a *cloud.Client (or
// another client that bounds its reads per procedure), that a ListReleases
// answer may be up to MaxListReleasesResponseBytes.
func DeclareListReleasesLimit(client any) {
	if d, ok := client.(interface {
		DeclareResponseLimit(limit int64, procedures ...string)
	}); ok {
		d.DeclareResponseLimit(MaxListReleasesResponseBytes, procListReleases)
	}
}

type wireGate struct {
	Name    string         `json:"name"`
	Status  string         `json:"status"`
	URL     string         `json:"url"`
	Summary string         `json:"summary"`
	Details map[string]any `json:"details"`
}

type wirePromotion struct {
	ID                  string     `json:"id"`
	BundleID            string     `json:"bundleId"`
	ReleaseVersion      string     `json:"releaseVersion"`
	FromEnvironmentName string     `json:"fromEnvironmentName"`
	PromotedByUserID    string     `json:"promotedByUserId"`
	PromotedByActor     string     `json:"promotedByActor"`
	Gates               []wireGate `json:"gates"`
	RecordedGates       []wireGate `json:"recordedGates"`
	Targets             []string   `json:"targets"`
	Note                string     `json:"note"`
	SupersededInFlight  bool       `json:"supersededInFlight"`
	RecordOnly          bool       `json:"recordOnly"`
	ImportedFrom        string     `json:"importedFrom"`
	CreatedAt           time.Time  `json:"createdAt"`
	Run                 *struct {
		URL      string `json:"url"`
		Provider string `json:"provider"`
	} `json:"run"`
}

type wireCommit struct {
	SHA     string    `json:"sha"`
	Subject string    `json:"subject"`
	Author  string    `json:"author"`
	Time    time.Time `json:"time"`
}

type wireRelease struct {
	Version    string    `json:"version"`
	Project    string    `json:"project"`
	GitCommit  string    `json:"gitCommit"`
	CreatedAt  time.Time `json:"createdAt"`
	Provenance *struct {
		Branch string `json:"branch"`
	} `json:"provenance"`
	Commits *struct {
		BaseRelease string       `json:"baseRelease"`
		BaseCommit  string       `json:"baseCommit"`
		Commits     []wireCommit `json:"commits"`
		Total       int          `json:"total"`
		Truncated   bool         `json:"truncated"`
	} `json:"commits"`
	// ComponentVersions is DeployRelease.component_versions, absent from a
	// control plane that predates it.
	ComponentVersions map[string]string `json:"componentVersions"`
}

type wireConvergence struct {
	ID             string    `json:"id"`
	PromotionID    string    `json:"promotionId"`
	State          string    `json:"state"`
	Reason         string    `json:"reason"`
	Message        string    `json:"message"`
	Cluster        string    `json:"cluster"`
	ObservedAt     time.Time `json:"observedAt"`
	FirstAttemptAt time.Time `json:"firstAttemptAt"`
	HealthyAt      time.Time `json:"healthyAt"`
}

type wireActivity struct {
	At    time.Time `json:"at"`
	Actor struct {
		Name string `json:"name"`
	} `json:"actor"`
	Verb   string `json:"verb"`
	Target struct {
		ID string `json:"id"`
	} `json:"target"`
	Via    string            `json:"via"`
	Detail map[string]string `json:"detail"`
}

// NewCloud reads a control plane's ledger for one forge project ("" for every
// project's releases).
func NewCloud(client Caller, project string) Cloud {
	DeclareListReleasesLimit(client)
	return Cloud{Client: client, Project: project}
}

// Load reads env's ledger through the control plane. An environment the
// control plane has never heard of has no history, and says so in a warning
// rather than failing: a typo and a never-deployed env look the same here.
func (c Cloud) Load(ctx context.Context, env string, since time.Time) (Data, error) {
	d := Data{Env: env}
	id, err := c.envID(ctx, env)
	if err != nil {
		return d, err
	}
	if id == "" {
		d.Warnings = append(d.Warnings, fmt.Sprintf("the control plane has no environment named %q", env))
		return d, nil
	}

	var newestFirst []wirePromotion
	before := ""
	for {
		req := map[string]any{"environmentId": id, "limit": pageLimit}
		if before != "" {
			req["beforePromotionId"] = before
		}
		var resp struct {
			Promotions []wirePromotion `json:"promotions"`
			Next       string          `json:"nextBeforePromotionId"`
		}
		if err := c.Client.Call(ctx, procListPromotions, req, &resp); err != nil {
			return d, fmt.Errorf("list promotions of %s: %w", env, err)
		}
		newestFirst = append(newestFirst, resp.Promotions...)
		before = resp.Next
		if before == "" {
			break
		}
		last := resp.Promotions[len(resp.Promotions)-1]
		if len(newestFirst) >= maxPromotions || (!since.IsZero() && last.CreatedAt.Before(since)) {
			d.Truncated = true
			break
		}
	}
	for i := len(newestFirst) - 1; i >= 0; i-- {
		d.Promotions = append(d.Promotions, promotionFromWire(env, newestFirst[i]))
	}

	d.Releases, err = c.releases(ctx)
	if err != nil {
		d.Warnings = append(d.Warnings, fmt.Sprintf("releases unreadable, directions fall back to unknown: %v", err))
	}

	c.attempts(ctx, id, &d)

	d.Activity, err = c.activity(ctx, id, since)
	if err != nil {
		d.Warnings = append(d.Warnings, fmt.Sprintf("activity unreadable, who/via comes from the ledger only: %v", err))
	}
	return d, nil
}

// LoadLive reads only what Timeline.At needs to name the release live in env at
// at: the newest promotion made by then (after any made since) and the deploy
// outcomes that say whether it had settled. It reads no releases and no
// activity, so its rows carry no direction, commits or component versions, and
// AtResult.Previous is unknown.
//
// `forge db query` and `forge obs trace` stamp that release on every answer.
// Load's whole history cost them about nine ListReleases pages a call, which
// was most of the ListReleases traffic of our own control plane (2026-12-26).
func (c Cloud) LoadLive(ctx context.Context, env string, at time.Time) (Data, error) {
	d := Data{Env: env}
	id, err := c.envID(ctx, env)
	if err != nil {
		return d, err
	}
	if id == "" {
		d.Warnings = append(d.Warnings, fmt.Sprintf("the control plane has no environment named %q", env))
		return d, nil
	}

	var newestFirst []wirePromotion
	// The newest promotion answers for the present; the past takes pages.
	limit, before := 1, ""
	for {
		req := map[string]any{"environmentId": id, "limit": limit}
		if before != "" {
			req["beforePromotionId"] = before
		}
		var resp struct {
			Promotions []wirePromotion `json:"promotions"`
			Next       string          `json:"nextBeforePromotionId"`
		}
		if err := c.Client.Call(ctx, procListPromotions, req, &resp); err != nil {
			return d, fmt.Errorf("list promotions of %s: %w", env, err)
		}
		found := false
		for _, p := range resp.Promotions {
			newestFirst = append(newestFirst, p)
			if found = !p.CreatedAt.After(at); found {
				break
			}
		}
		if found || resp.Next == "" || len(resp.Promotions) == 0 {
			break
		}
		if len(newestFirst) >= maxPromotions {
			d.Truncated = true
			break
		}
		limit, before = pageLimit, resp.Next
	}
	for i := len(newestFirst) - 1; i >= 0; i-- {
		d.Promotions = append(d.Promotions, promotionFromWire(env, newestFirst[i]))
	}
	if len(d.Promotions) > 0 {
		c.attempts(ctx, id, &d)
	}
	return d, nil
}

// FirstDeploy is when env was first deployed, for a caller that only cares
// whether that was after a moment: zero when a promotion was made by then, and
// when the ledger does not prove it. It does not when it is empty, and when
// its oldest row is a record of what something else deployed (record-only, or
// imported from a file), which may have been running before.
//
// The answer is about what the control plane ran. An env whose workloads
// something else runs may have been live before its first promotion.
func FirstDeploy(ctx context.Context, c Cloud, env string, after time.Time) (time.Time, error) {
	id, err := c.envID(ctx, env)
	if err != nil || id == "" {
		return time.Time{}, err
	}
	var oldest wirePromotion
	for before, read := "", 0; ; {
		req := map[string]any{"environmentId": id, "limit": pageLimit}
		if before != "" {
			req["beforePromotionId"] = before
		}
		var resp struct {
			Promotions []wirePromotion `json:"promotions"`
			Next       string          `json:"nextBeforePromotionId"`
		}
		if err := c.Client.Call(ctx, procListPromotions, req, &resp); err != nil {
			return time.Time{}, fmt.Errorf("list promotions of %s: %w", env, err)
		}
		for _, p := range resp.Promotions {
			if !p.CreatedAt.After(after) {
				return time.Time{}, nil
			}
			oldest = p
		}
		if resp.Next == "" {
			break
		}
		if read += len(resp.Promotions); read >= maxPromotions || len(resp.Promotions) == 0 {
			return time.Time{}, nil // the rest of the history was not read
		}
		before = resp.Next
	}
	if oldest.RecordOnly || oldest.ImportedFrom != "" {
		return time.Time{}, nil
	}
	return oldest.CreatedAt, nil
}

// attempts adds the environment's newest deploy outcomes to d. Unreadable, they
// cost the rollouts, not the timeline.
func (c Cloud) attempts(ctx context.Context, envID string, d *Data) {
	var convs struct {
		Convergences []wireConvergence `json:"convergences"`
	}
	if err := c.Client.Call(ctx, procListConvergences, map[string]any{"environmentId": envID, "limit": 200}, &convs); err != nil {
		d.Warnings = append(d.Warnings, fmt.Sprintf("convergences unreadable, rollouts and failed deploys are not shown: %v", err))
	}
	for _, v := range convs.Convergences {
		d.Attempts = append(d.Attempts, attemptFromWire(v))
	}
}

// releases reads the project's newest maxReleases releases, a page at a time.
// A page the control plane cut short is not the last: only an empty cursor is.
// On an error it returns the pages it had read, so a promotion of a recent
// release keeps its direction.
func (c Cloud) releases(ctx context.Context) ([]release.Release, error) {
	var out []release.Release
	before := ""
	seen := map[string]bool{}
	for {
		req := map[string]any{"limit": releasePageLimit}
		if c.Project != "" {
			req["project"] = c.Project
		}
		if before != "" {
			req["beforeReleaseId"] = before
		}
		var resp struct {
			Releases []wireRelease `json:"releases"`
			Next     string        `json:"nextBeforeReleaseId"`
		}
		if err := c.Client.Call(ctx, procListReleases, req, &resp); err != nil {
			return out, err
		}
		for _, r := range resp.Releases {
			out = append(out, releaseFromWire(r))
		}
		if resp.Next == "" || len(out) >= maxReleases {
			return out, nil
		}
		// A cursor seen before would page forever.
		if seen[resp.Next] {
			return out, fmt.Errorf("the control plane's ListReleases named page %q twice", resp.Next)
		}
		seen[resp.Next] = true
		before = resp.Next
	}
}

// CompareReleases asks the control plane what changed between two releases,
// for the environment's bundles. The caller decodes the part of the answer it
// shows into out.
func CompareReleases(ctx context.Context, c Cloud, from, to, envName string, out any) error {
	id, err := c.envID(ctx, envName)
	if err != nil {
		return err
	}
	req := map[string]any{"fromVersion": from, "toVersion": to, "project": c.Project}
	if id != "" {
		req["environmentId"] = id
	}
	return c.Client.Call(ctx, procCompareReleases, req, out)
}

func (c Cloud) envID(ctx context.Context, env string) (string, error) {
	req := map[string]any{"search": env}
	if c.Project != "" {
		req["project"] = c.Project
	}
	var resp struct {
		Environments []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Project string `json:"project"`
		} `json:"environments"`
	}
	if err := c.Client.Call(ctx, procListEnvironments, req, &resp); err != nil {
		return "", fmt.Errorf("resolve environment %q: %w", env, err)
	}
	var ids []string
	for _, e := range resp.Environments {
		if e.Name == env && (e.Project == "" || c.Project == "" || e.Project == c.Project) {
			ids = append(ids, e.ID)
		}
	}
	switch len(ids) {
	case 0:
		return "", nil
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("the control plane returned %d environments named %q; refusing to guess", len(ids), env)
}

func (c Cloud) activity(ctx context.Context, envID string, since time.Time) ([]Activity, error) {
	org, err := cloud.ResolveOrganization(ctx, c.Client)
	if err != nil {
		return nil, err
	}
	scope := map[string]any{"orgId": org, "envIds": []string{envID}}
	if !since.IsZero() {
		scope["timeRange"] = map[string]any{"start": since.UTC().Format(time.RFC3339)}
	}
	var resp struct {
		Events []wireActivity `json:"events"`
	}
	req := map[string]any{"scope": scope, "verb": "promote", "pageSize": 200}
	if err := c.Client.Call(ctx, procListActivity, req, &resp); err != nil {
		return nil, err
	}
	out := make([]Activity, 0, len(resp.Events))
	for _, e := range resp.Events {
		out = append(out, Activity{
			At: e.At, Verb: e.Verb, TargetID: e.Target.ID,
			ActorName: e.Actor.Name, Via: e.Via, Detail: e.Detail,
		})
	}
	return out, nil
}

func promotionFromWire(env string, w wirePromotion) release.Promotion {
	p := release.Promotion{
		ID: w.ID, BundleID: w.BundleID, Env: env, Release: w.ReleaseVersion, Kind: release.KindPromote,
		FromEnv:    w.FromEnvironmentName,
		PromotedBy: release.Actor{User: w.PromotedByUserID, Actor: w.PromotedByActor},
		Gates:      gatesFromWire(w.Gates), RecordedGates: gatesFromWire(w.RecordedGates),
		Targets: w.Targets, Note: w.Note, SupersededInFlight: w.SupersededInFlight,
		PromotedAt: w.CreatedAt,
		RecordOnly: w.RecordOnly,
	}
	if w.Run != nil {
		p.Run = release.Run{URL: w.Run.URL, Provider: w.Run.Provider}
	}
	return p
}

func gatesFromWire(ws []wireGate) []release.Gate {
	var out []release.Gate
	for _, w := range ws {
		status, raw := release.GateStatusFromStored(w.Status)
		out = append(out, release.Gate{Name: w.Name, Status: status, RawStatus: raw, URL: w.URL, Summary: w.Summary, Details: w.Details})
	}
	return out
}

func releaseFromWire(w wireRelease) release.Release {
	r := release.Release{Version: w.Version, Project: w.Project, CreatedAt: w.CreatedAt, Git: release.Git{Commit: w.GitCommit}}
	if w.Provenance != nil {
		r.Provenance = &release.Provenance{Branch: w.Provenance.Branch}
	}
	if w.Commits != nil {
		cr := &release.CommitRange{
			BaseRelease: w.Commits.BaseRelease, BaseCommit: w.Commits.BaseCommit,
			Commits: []release.Commit{}, Total: w.Commits.Total, Truncated: w.Commits.Truncated,
		}
		for _, c := range w.Commits.Commits {
			cr.Commits = append(cr.Commits, release.Commit{SHA: c.SHA, Subject: c.Subject, Author: c.Author, Time: c.Time})
		}
		r.Commits = cr
	}
	// Evidence, never a reason the timeline cannot be read: a set that does
	// not validate is dropped.
	if len(w.ComponentVersions) > 0 && release.ValidateComponentVersions(w.ComponentVersions) == nil {
		r.ComponentVersions = w.ComponentVersions
	}
	return r
}

// attemptFromWire reads a convergence: the control plane's own observation
// that an environment did, or did not, reach the intent a promotion names.
func attemptFromWire(w wireConvergence) Attempt {
	a := Attempt{ID: w.ID, PromotionID: w.PromotionID, Cluster: w.Cluster, StartedAt: w.FirstAttemptAt}
	if w.State == "failed" {
		a.Status = StatusFailed
		a.FinishedAt = w.ObservedAt
		a.Reason = firstNonEmpty(w.Reason, w.Message)
		if w.Reason != "" && w.Message != "" {
			a.Reason = w.Reason + ": " + w.Message
		}
		return a
	}
	a.Status = StatusSucceeded
	a.FinishedAt = w.HealthyAt
	if a.FinishedAt.IsZero() {
		a.FinishedAt = w.ObservedAt
	}
	return a
}

// ErrTraceNotFound is returned by TraceStart when the control plane holds no
// span of the trace in its retention window.
var ErrTraceNotFound = errors.New("no such trace in the last 7 days")

// traceWindow is how far back a trace is looked for: the traces TTL, and the
// most GetTrace accepts. A minute short of it, so the boundary itself is never
// the reason a request is refused.
const traceWindow = 7*24*time.Hour - time.Minute

// TraceStart returns when a trace began (its earliest span), which is the
// instant `env releases at` asks "which release was live" about.
func TraceStart(ctx context.Context, c Cloud, env, traceID string, now time.Time) (time.Time, error) {
	tid, err := obsquery.NormalizeTraceID(traceID)
	if err != nil {
		return time.Time{}, err
	}
	scope, err := c.obsScope(ctx, env)
	if err != nil {
		return time.Time{}, err
	}
	scope["timeRange"] = map[string]any{
		"start": now.Add(-traceWindow).UTC().Format(time.RFC3339),
		"end":   now.UTC().Format(time.RFC3339),
	}
	var resp struct {
		Spans []struct {
			StartTime time.Time `json:"startTime"`
		} `json:"spans"`
	}
	if err := c.Client.Call(ctx, procGetTrace, map[string]any{"scope": scope, "traceId": tid}, &resp); err != nil {
		return time.Time{}, fmt.Errorf("get trace %s: %w", tid, err)
	}
	var first time.Time
	for _, s := range resp.Spans {
		if !s.StartTime.IsZero() && (first.IsZero() || s.StartTime.Before(first)) {
			first = s.StartTime
		}
	}
	if first.IsZero() {
		return time.Time{}, fmt.Errorf("%w: %s", ErrTraceNotFound, tid)
	}
	return first.UTC(), nil
}

// ReleaseHealth asks the observability service whether a promotion made
// things worse. Callers treat a failure as "no verdict", not as a failed read
// of the timeline: a control plane that predates the RPC answers Unimplemented.
func ReleaseHealth(ctx context.Context, c Cloud, env, promotionID string) (Health, error) {
	scope, err := c.obsScope(ctx, env)
	if err != nil {
		return Health{}, err
	}
	var resp struct {
		Verdict       string `json:"verdict"`
		AfterComplete bool   `json:"afterComplete"`
		Findings      []struct {
			Message string `json:"message"`
		} `json:"findings"`
	}
	req := map[string]any{"scope": scope, "promotionId": promotionID}
	if err := c.Client.Call(ctx, procGetReleaseHealth, req, &resp); err != nil {
		return Health{}, fmt.Errorf("get release health of %s: %w", promotionID, err)
	}
	verdict := strings.ToLower(strings.TrimPrefix(resp.Verdict, "RELEASE_VERDICT_"))
	if verdict == "" || verdict == "unspecified" {
		return Health{}, fmt.Errorf("the control plane returned no verdict for %s", promotionID)
	}
	h := Health{Verdict: verdict}
	switch {
	case len(resp.Findings) > 0:
		h.Detail = resp.Findings[0].Message
		if n := len(resp.Findings); n > 1 {
			h.Detail += fmt.Sprintf(" (+%d more)", n-1)
		}
	case !resp.AfterComplete:
		h.Detail = "the after window is still open"
	}
	return h, nil
}

// obsScope is the QueryScope fields every observability read carries: the
// org, the one environment, and the project when there is one.
func (c Cloud) obsScope(ctx context.Context, env string) (map[string]any, error) {
	id, err := c.envID(ctx, env)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, fmt.Errorf("the control plane has no environment named %q", env)
	}
	org, err := cloud.ResolveOrganization(ctx, c.Client)
	if err != nil {
		return nil, err
	}
	scope := map[string]any{"orgId": org, "envIds": []string{id}}
	if c.Project != "" {
		scope["projectId"] = c.Project
	}
	return scope, nil
}
