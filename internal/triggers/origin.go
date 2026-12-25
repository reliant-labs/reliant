// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/provenance"
	"github.com/reliant-labs/reliant/internal/triggers/lineage"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// IntentWindow is how long after a write an event may still be attributed to it
// by target and content (an "intent" match). An echo arrives within moments; the
// window is generous enough for a slow webhook queue and short enough that a
// person who happens to say the same thing an hour later is not mistaken for us.
const IntentWindow = 10 * time.Minute

// LedgerReader is the write ledger as the origin enricher reads it. It is
// declared here, at the consumer; writeledger.Ledger satisfies it.
type LedgerReader interface {
	GetIntegrationWriteByObject(ctx context.Context, integration, scope, objectKind, objectID string) (*core.IntegrationWrite, error)
	ListRecentIntegrationWrites(ctx context.Context, integration, scope string, since time.Time, limit int) ([]*core.IntegrationWrite, error)
}

// RunLineage finds the lineage of the run that wrote. store.TriggerEventExtStore
// satisfies it.
type RunLineage interface {
	lineage.LaunchEventReader
}

// OriginEnricher resolves trigger.origin for an arriving integration event: did
// a run of Reliant's cause it, and which.
//
// Attribution is evidence-weighed, strongest first:
//
//	exact    the event's own object id is one the ledger recorded a run creating
//	intent   same target, event type and content as a recent ledger entry
//	app      the event came from Reliant's own GitHub App; the run is unknown
//	claimed  a Reliant-Run commit trailer: spoofable, so it may only suppress
//
// Everything the event says about itself is sender-controlled, so none of it is
// ever authority: a match only ever tells a workflow "ignore this" or "this was
// us", and the one signal a stranger can forge outright (the trailer) is the
// weakest and carries no run identity.
type OriginEnricher struct {
	ledger  LedgerReader
	lineage RunLineage
	// appSlug is Reliant's own GitHub App slug, lowercased; "" disables the app
	// and claimed tiers' reliance on it.
	appSlug string
	now     func() time.Time
}

// NewOriginEnricher builds the enricher. appSlug is the GitHub App slug
// (reliant-labs in production); empty means no event is attributed to the App.
func NewOriginEnricher(ledger LedgerReader, lin RunLineage, appSlug string) *OriginEnricher {
	return &OriginEnricher{ledger: ledger, lineage: lin, appSlug: strings.ToLower(strings.TrimSpace(appSlug)), now: time.Now}
}

var _ Enricher = (*OriginEnricher)(nil)

// Enrich resolves the origin of ev for trigger. It never fails the event: an
// error reading the ledger is logged and the event is treated as not caused by
// Reliant. That is safe for the loop guard only because the lineage cap needs no
// ledger.
//
// An event that carries no echo (another source, another integration) is not
// looked at: it has no origin, which readers treat as "not caused by Reliant".
func (e *OriginEnricher) Enrich(ctx context.Context, trigger *core.Trigger, ev InboundEvent) (Enrichment, error) {
	return e.enrichIn(ctx, nil, trigger, ev)
}

var _ batchEnricher = (*OriginEnricher)(nil)

// enrichIn is Enrich for one of the triggers an arrival reaches: the ledger
// match and the writing run's lineage depend on the event alone, so they are
// read once per batch rather than once per trigger. A nil batch reads them.
func (e *OriginEnricher) enrichIn(ctx context.Context, batch *Batch, trigger *core.Trigger, ev InboundEvent) (Enrichment, error) {
	if e == nil || ev.Echo == nil || ev.Kind != core.TriggerEventKindIntegration || ev.Echo.Scope == "" {
		return Enrichment{}, nil
	}
	integration, _ := ev.Payload["integration"].(string)
	if integration != "github" && integration != "linear" {
		return Enrichment{}, nil
	}
	return Enrichment{Origin: e.resolve(ctx, batch, trigger, integration, ev.Echo)}, nil
}

func (e *OriginEnricher) resolve(ctx context.Context, batch *Batch, trigger *core.Trigger, integration string, echo *provenance.Echo) *core.TriggerOrigin {
	none := &core.TriggerOrigin{Confidence: core.OriginNone, Actor: core.OriginActorUnknown}

	write, confidence := e.match(ctx, batch, integration, echo)
	switch {
	case write != nil:
		return e.fromWrite(ctx, batch, trigger, write, confidence)
	case e.isApp(echo):
		return &core.TriggerOrigin{CausedByReliant: true, Confidence: core.OriginApp, Actor: core.OriginActorApp}
	case echo.RunTrailer != "":
		return &core.TriggerOrigin{CausedByReliant: true, Confidence: core.OriginClaimed, Actor: core.OriginActorUnknown}
	}
	return none
}

// match finds the ledger entry an echo is the consequence of: by object id first
// (exact), then by target and content inside the window (intent). Through a
// batch, one arrival's echo is matched once for all its triggers.
func (e *OriginEnricher) match(ctx context.Context, batch *Batch, integration string, echo *provenance.Echo) (*core.IntegrationWrite, core.OriginConfidence) {
	key, err := json.Marshal(struct {
		Integration string           `json:"i"`
		Echo        *provenance.Echo `json:"e"`
	}{integration, echo})
	if batch == nil || err != nil {
		got, _ := e.readMatch(ctx, integration, echo)
		return got.write, got.confidence
	}
	got, _ := batch.echoes.get(string(key), func() (echoMatch, error) {
		return e.readMatch(ctx, integration, echo)
	})
	return got.write, got.confidence
}

// echoMatch is match's answer: the write an echo is the consequence of, and
// how sure.
type echoMatch struct {
	write      *core.IntegrationWrite
	confidence core.OriginConfidence
}

// readMatch reads match's answer from the ledger. A ledger read that failed
// is logged and the answer is the best without it, as always; the error is
// returned too, so a batch does not keep that answer for the next trigger.
func (e *OriginEnricher) readMatch(ctx context.Context, integration string, echo *provenance.Echo) (echoMatch, error) {
	none := echoMatch{confidence: core.OriginNone}
	if e.ledger == nil {
		return none, nil
	}
	// A Linear issue is written to by its UUID or its identifier, and its
	// event names both: a write recorded under either scope is ours.
	scopes := []string{echo.Scope}
	if echo.AltScope != "" && echo.AltScope != echo.Scope {
		scopes = append(scopes, echo.AltScope)
	}
	var readErr error
	if echo.ObjectID != "" && echo.ObjectKind != "" {
		for _, scope := range scopes {
			w, err := e.ledger.GetIntegrationWriteByObject(ctx, integration, scope, echo.ObjectKind, echo.ObjectID)
			switch {
			case err == nil && echoableBy(w, echo):
				return echoMatch{w, core.OriginExact}, nil
			case err != nil && !errors.Is(err, core.ErrIntegrationWriteNotFound):
				slog.WarnContext(ctx, "origin: could not read the write ledger by object", "scope", scope, "error", err)
				readErr = err
			}
		}
	}
	for _, scope := range scopes {
		recent, err := e.ledger.ListRecentIntegrationWrites(ctx, integration, scope, e.now().Add(-IntentWindow), 50)
		if err != nil {
			slog.WarnContext(ctx, "origin: could not read the write ledger", "scope", scope, "error", err)
			return none, err
		}
		for _, w := range recent {
			if intentMatches(w, echo) {
				return echoMatch{w, core.OriginIntent}, readErr
			}
		}
	}
	return none, readErr
}

// lineageOf is the lineage of the run chatID, read once per batch.
func (e *OriginEnricher) lineageOf(ctx context.Context, batch *Batch, chatID string) (lineage.Lineage, error) {
	if batch == nil {
		return lineage.Of(ctx, e.lineage, chatID)
	}
	return batch.lineages.get(chatID, func() (lineage.Lineage, error) {
		return lineage.Of(ctx, e.lineage, chatID)
	})
}

// echoableBy reports whether a write can produce this event type: an id match
// on a comment is only ours if the event is about a comment, not an unrelated
// event that happens to carry the same number.
func echoableBy(w *core.IntegrationWrite, echo *provenance.Echo) bool {
	c := provenance.CorrelationFromMap(w.Correlation)
	return len(c.Events) == 0 || contains(c.Events, echo.EventType)
}

// intentMatches is the weaker, content-based match: the write and the event
// agree on what was done, to what, in how many words. Every comparison is on
// fields both sides have; a field only one side has is not a mismatch (the
// ledger cannot know a creation's number yet), but at least one content field
// must agree, so a bare "same repository, same event type" never attributes.
func intentMatches(w *core.IntegrationWrite, echo *provenance.Echo) bool {
	// Linear's primary scope names the globally unique issue UUID. Never
	// intent-match a legacy identifier scope: ENG-42 can exist in multiple
	// workspaces. Completed legacy comments still match by their object ID.
	if w.Integration == "linear" && w.Scope != echo.Scope {
		return false
	}
	c := provenance.CorrelationFromMap(w.Correlation)
	if !sameObjectKind(c.ObjectKind, echo.ObjectKind) || !contains(c.Events, echo.EventType) {
		return false
	}
	// A Linear write whose response named the object it created is matched
	// by that id alone (exact, above). Content stands in for the id only
	// while the response is not yet recorded: an echo that beats it.
	if w.Integration == "linear" && w.ObjectID != "" && echo.ObjectID != "" && w.ObjectID != echo.ObjectID {
		return false
	}
	// Where: the same issue, pull request or branch. A creation's target is the
	// repository until its response names the number, so it matches by scope.
	if w.Target != w.Scope && echo.Target != "" && w.Target != echo.Target {
		return false
	}
	agreed := 0
	check := func(want, got string) bool {
		if want == "" || got == "" {
			return true
		}
		if want != got {
			return false
		}
		agreed++
		return true
	}
	if !check(c.BodySHA256, echo.BodySHA256) || !check(c.Label, echo.Label) ||
		!check(c.Branch, echo.Branch) || !check(c.ReviewState, echo.ReviewState) {
		return false
	}
	if c.HeadSHA != "" && echo.HeadSHA != "" {
		if !strings.HasPrefix(echo.HeadSHA, c.HeadSHA) {
			return false
		}
		agreed++
	}
	if c.State != "" && echo.State != "" {
		if !strings.EqualFold(c.State, echo.State) {
			return false
		}
		agreed++
	}
	// A label written among several (an issue created with labels) matches any.
	if c.Label == "" && echo.Label != "" && contains(c.Labels, echo.Label) {
		agreed++
	}
	// A Linear issue's id is chosen before it is created, so the scope of the
	// write that creates it already names the object its creation reports.
	if w.Integration == "linear" && echo.ObjectID != "" && w.Scope == provenance.LinearScope(echo.ObjectID) {
		agreed++
	}
	// An assignment echo (Linear's) names the one assignee it set; a write
	// that assigned someone else did not cause it.
	if len(echo.Assignees) > 0 {
		if !contains(c.Assignees, echo.Assignees[0]) {
			return false
		}
		agreed++
	}
	return agreed > 0
}

// sameObjectKind reports whether a write on an object of kind write can echo
// as an event about an object of kind echo. A pull request is an issue to
// GitHub's issues API: issue.labels.add (and the other issue writes) on a
// pull request's number echoes as pull_request.labeled, whose object is the
// pull request. Which events a write can echo as is still decided by its
// Events, so this only lets those listed pull_request.* echoes through.
func sameObjectKind(write, echo string) bool {
	return write == echo || (write == provenance.KindIssue && echo == provenance.KindPullRequest)
}

// fromWrite builds the origin for an event a ledger entry caused.
//
// Whose run it was is shown only to the SAME owner's triggers. One event fans out
// to every user whose trigger it reaches, and another user's trigger learns that
// Reliant caused it and nothing about whose run. How DEEP the writing run's chain
// is, though, is not identity, and the loop cap must count it for everyone: a
// cross-user pair of workflows is a loop like any other.
func (e *OriginEnricher) fromWrite(ctx context.Context, batch *Batch, trigger *core.Trigger, w *core.IntegrationWrite, confidence core.OriginConfidence) *core.TriggerOrigin {
	actor := core.OriginActorOwner
	if w.Actor == core.IntegrationActorApp {
		actor = core.OriginActorApp
	}
	var chain lineage.Lineage
	if w.ChatID != "" && e.lineage != nil {
		var err error
		if chain, err = e.lineageOf(ctx, batch, w.ChatID); err != nil {
			// An unreadable lineage must not silently become depth 0, which would
			// let a chain grow unbounded: treat it as AT the cap, which refuses to
			// launch from it.
			slog.WarnContext(ctx, "origin: could not read the writing run's lineage; treating it as at the cap",
				"run_id", w.ChatID, "error", err)
			chain = make(lineage.Lineage, lineage.MaxDepth)
		}
	}
	if w.UserID != trigger.UserID {
		return &core.TriggerOrigin{CausedByReliant: true, Confidence: confidence, Actor: actor, Foreign: true, Depth: chain.Depth()}
	}
	return &core.TriggerOrigin{
		CausedByReliant: true, Confidence: confidence, Actor: actor,
		RunID: w.ChatID, Workflow: w.WorkflowName, TriggerName: w.TriggerName, WriteID: w.ID,
		SameWorkflow: sameWorkflow(trigger, w),
		Lineage:      chain.ToCore(), Depth: chain.Depth(),
	}
}

// sameWorkflow: the run that wrote is a run of the workflow trigger belongs to.
// Names compare the way the launcher and workflow_event matching do
// (runevents.WorkflowRef), so a display name and its slug are one workflow.
func sameWorkflow(trigger *core.Trigger, w *core.IntegrationWrite) bool {
	if trigger.Workflow == "" || w.WorkflowName == "" {
		return false
	}
	return runevents.WorkflowRef(trigger.Workflow) == runevents.WorkflowRef(w.WorkflowName)
}

// isApp: the event came from Reliant's own App: an object it created, or its bot
// as the sender.
func (e *OriginEnricher) isApp(echo *provenance.Echo) bool {
	if e.appSlug == "" {
		return false
	}
	if echo.AppSlug == e.appSlug {
		return true
	}
	return echo.SenderType == "Bot" && strings.EqualFold(strings.TrimSuffix(echo.SenderLogin, "[bot]"), e.appSlug)
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
