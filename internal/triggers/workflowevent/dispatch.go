// Copyright (c) 2025 Reliant Labs
package workflowevent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/lineage"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// sourceReadTimeout bounds the reads of the run an event came from.
const sourceReadTimeout = 30 * time.Second

// The reasons a firing's event shows when its source run kept it from firing.
const (
	endUserRunSkipped = "Not run: that run was for one of your end users. To include them, add end_user_runs: true to this workflow_event trigger."
	sourceRunUnread   = "Not run: the run that caused this event could not be read, and Reliant stopped retrying."
)

// What failed, where an error's own text is left out (runevents.ErrorFor).
const (
	buildFailed  = "the run's inputs or prompt could not be built from this event"
	launchFailed = "the run could not be launched"
)

// Repo is the slice of the repository dispatch reads and writes. The
// signatures match rowreads.Repo's, so it satisfies it structurally.
type Repo interface {
	triggers.OwnerSource
	CreateTriggerEvent(ctx context.Context, ev *core.TriggerEvent) (created bool, err error)
	GetTriggerEventByDedupe(ctx context.Context, kind core.TriggerEventKind, dedupeKey string) (*core.TriggerEvent, error)
}

// ChatRowReader reads a chat's row. store.ChatExtStore satisfies it.
type ChatRowReader interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
}

// TriggerReads is what a dispatch reads: the event owner's triggers, the
// launch event of a run (its lineage and end-user mark), and the chat of a run
// that has no launch event or whose event does not say whose run it was. The
// generated trigger and chat stores answer it.
type TriggerReads interface {
	lineage.LaunchEventReader
	ChatRowReader
	ListTriggersForUser(ctx context.Context, f core.TriggerFilters) ([]*core.Trigger, error)
}

// Launcher is the one door a run starts through. Implemented by
// *launch.Launcher.
type Launcher interface {
	Launch(ctx context.Context, ev launch.Event, spec launch.Spec) (*launch.Result, error)
}

// Spec is what matching needs from a trigger: its source and its CEL filter.
// Both a stored row and a workflow definition's `triggers:` block yield one.
type Spec struct {
	Source Source
	// Filter is a CEL bool over the `trigger` root the launched run would
	// see. Empty matches every event.
	Filter string
	// Inputs maps workflow inputs to templates over `trigger`; set for an
	// activation of a declared trigger.
	Inputs map[string]string
	// Declaration is the declared trigger an activation fires from; nil for
	// an ad hoc trigger. It types activation.params.
	Declaration *triggers.Declaration
}

// SpecOf reads a stored trigger's workflow_event spec: Source from its config,
// filter from the row.
func SpecOf(t *core.Trigger) (Spec, error) {
	var src Source
	if len(t.Config) > 0 {
		if err := json.Unmarshal(t.Config, &src); err != nil {
			return Spec{}, fmt.Errorf("trigger %s: workflow_event config: %w", t.ID, err)
		}
	}
	return Spec{Source: src, Filter: triggerFilter(t)}, nil
}

// Dispatcher fires the workflow_event triggers a run event matches.
type Dispatcher struct {
	repo      Repo
	reads     TriggerReads
	launcher  Launcher
	filter    FilterFunc
	workflows triggers.WorkflowResolver
	now       func() time.Time
	pause     *triggers.AutoPause
	firer     Firer
	pools     triggers.PoolCatalogs
}

// Firer launches a recorded firing, on a member of its trigger's machine pool
// when it has one, or leaves it pending until the pool and its workflow's
// concurrency limit have room. *triggers.EventFirer implements it.
type Firer interface {
	FireInSpan(ctx context.Context, in triggers.EventFireInput) (*triggers.FireOutput, error)
}

// WithFirer makes a firing of a workflow with a concurrency limit count against
// it, and one of a pool-bound trigger run on a member of its pool, each waiting
// its turn like every other trigger kind's: the dispatcher records it pending
// and hands it to f. Without it, such a firing is retried rather than launched
// past the limit or off the pool.
func (d *Dispatcher) WithFirer(f Firer) *Dispatcher {
	d.firer = f
	return d
}

// WithPoolCatalogs lets the dispatcher match and filter a pool-bound trigger by
// its pool's agreed catalog, the one its run is placed on. Without it, such a
// trigger's events are retried rather than decided against the union.
func (d *Dispatcher) WithPoolCatalogs(pools triggers.PoolCatalogs) *Dispatcher {
	d.pools = pools
	return d
}

// WithAutoPause lets the dispatcher pause a trigger whose creator left its
// org (triggers.AutoPause). Without it, each such match is recorded as
// failed.
func (d *Dispatcher) WithAutoPause(p *triggers.AutoPause) *Dispatcher {
	d.pause = p
	return d
}

// NewDispatcher builds a dispatcher. filter nil uses EvaluateFilter.
func NewDispatcher(repo Repo, reads TriggerReads, launcher Launcher, filter FilterFunc) *Dispatcher {
	if filter == nil {
		filter = EvaluateFilter
	}
	return &Dispatcher{repo: repo, reads: reads, launcher: launcher, filter: filter, now: time.Now}
}

// WithWorkflows lets the dispatcher read an activation's declaration. Without
// it, an activation's matches are recorded as failed rather than matched
// against a projection that may be stale.
func (d *Dispatcher) WithWorkflows(workflows triggers.WorkflowResolver) *Dispatcher {
	d.workflows = workflows
	return d
}

// specIn is a trigger's effective spec: an activation's from its workflow's
// declaration, read through workflows (the dispatcher's, or that bound to a
// firing's catalog snapshot); an ad hoc trigger's from its row.
func (d *Dispatcher) specIn(ctx context.Context, workflows triggers.WorkflowResolver, t *core.Trigger) (Spec, error) {
	if t.WorkflowTrigger == nil || *t.WorkflowTrigger == "" {
		return SpecOf(t)
	}
	if workflows == nil {
		return Spec{}, &triggers.DeclarationError{Workflow: t.Workflow, Name: *t.WorkflowTrigger,
			Reason: "this server cannot read declared triggers"}
	}
	decl, err := triggers.ResolveDeclaration(ctx, workflows, t)
	if err != nil {
		return Spec{}, err
	}
	var src Source
	if err := json.Unmarshal(decl.Source.Config, &src); err != nil {
		return Spec{}, fmt.Errorf("trigger %s: declared workflow_event config: %w", t.ID, err)
	}
	return Spec{Source: src, Filter: decl.Filter, Inputs: decl.Inputs, Declaration: decl}, nil
}

// Result is one trigger's verdict on one run event.
type Result struct {
	TriggerID string
	Outcome   core.TriggerEventOutcome
	Detail    string
	ChatID    string
}

// Dispatch matches ev against its owner's enabled workflow_event triggers and
// launches a run for each match. It is idempotent: every launch and every
// recorded skip is keyed by (trigger, run event), so a retry repeats nothing.
//
// The error is non-nil only for failures worth retrying (a database blip, the
// launcher's internal errors). A trigger that can never launch as configured
// is recorded as a failed event and does not fail the dispatch, so one broken
// trigger cannot block the others.
func (d *Dispatcher) Dispatch(ctx context.Context, ev *core.RunEvent) ([]Result, error) {
	return d.dispatch(ctx, ev, false)
}

// dispatch is Dispatch. lastAttempt says there is no retry after this one: a
// trigger whose source run cannot be read then records a failed event instead
// of asking to be retried.
func (d *Dispatcher) dispatch(ctx context.Context, ev *core.RunEvent, lastAttempt bool) ([]Result, error) {
	// Same owner only. The listing is scoped by the EVENT's owner, so another
	// user's trigger is never even considered.
	candidates, err := d.reads.ListTriggersForUser(ctx, core.TriggerFilters{UserID: ev.UserID})
	if err != nil {
		return nil, fmt.Errorf("list triggers of %s: %w", ev.UserID, err)
	}

	// Every trigger this event is matched against reads the same catalogs:
	// read (and pin) each once for the whole dispatch.
	workflows := triggers.ForOneArrival(d.workflows)
	pools := triggers.PoolCatalogsForOneArrival(d.pools)
	var (
		source    *sourceRun
		results   []Result
		retryable []error
	)
	for _, trigger := range candidates {
		if !candidate(trigger, ev) {
			continue
		}
		// A retry of a dispatch that already launched this firing resumes
		// it against the definition it recorded: its declaration, admission
		// and run read that snapshot, whatever was pushed since.
		prior, err := d.recordedFiring(ctx, trigger, ev)
		if err != nil {
			retryable = append(retryable, err)
			continue
		}
		if prior != nil && (prior.Outcome == core.TriggerEventPending || prior.CapacityOrder != nil ||
			prior.Outcome == core.TriggerEventLaunched && trigger.MachinePoolID != "") {
			// Already handed to the firer, which resumes it by its row. A
			// pool's firing with no concurrency limit has no capacity order,
			// and only the firer gives its run the pool as an input.
			res, err := d.traced(ctx, trigger, ev, prior.Definition, func(ctx context.Context) (*Result, error) {
				return d.fireRecorded(ctx, trigger, prior)
			})
			results, retryable = appendResult(results, retryable, res, err)
			continue
		}
		var recorded *core.TriggerEventDefinition
		if prior != nil && prior.Outcome == core.TriggerEventLaunched {
			recorded = prior.Definition
		}
		var spec Spec
		bound, specErr := triggers.BoundToPoolCatalog(ctx, pools, trigger)
		if specErr == nil {
			trigger = bound
			spec, specErr = d.specIn(ctx, triggers.PinnedTo(workflows, recorded), trigger)
		}
		var declErr *triggers.DeclarationError
		switch {
		case specErr == nil:
			// Kind and workflow mismatches are filtered BEFORE any row is
			// written: an hourly run of an unrelated workflow is not an
			// event this trigger saw, and recording it would bury the ones
			// it did.
			if !spec.Source.Matches(ev.WorkflowName, ev.Outcome) {
				continue
			}
		case errors.As(specErr, &declErr):
			// A broken activation is recorded on every event it would have
			// matched under its last projection, so the owner sees why it
			// went quiet; it never fires.
			if prev, prevErr := SpecOf(trigger); prevErr == nil && !prev.Source.Matches(ev.WorkflowName, ev.Outcome) {
				continue
			}
		case bound == nil || trigger.WorkflowTrigger != nil:
			// The pool or the workflow could not be READ: retry the
			// dispatch.
			retryable = append(retryable, fmt.Errorf("resolve trigger %s: %w", trigger.ID, specErr))
			continue
		}

		if source == nil {
			source = d.readSourceRun(ctx, ev)
		}
		if source.err != nil {
			if !lastAttempt {
				return results, errors.Join(append(retryable, source.err)...)
			}
			logging.ErrorContext(ctx, "[workflowevent] gave up reading a run event's source run",
				"triggerID", trigger.ID, "runEventID", ev.ID, "chatID", ev.ChatID, "error", source.err)
			res, recErr := d.traced(ctx, trigger, ev, recorded, func(ctx context.Context) (*Result, error) {
				return d.record(ctx, trigger, source.event, nil, nil, core.TriggerEventFailed, sourceRunUnread)
			})
			results, retryable = appendResult(results, retryable, res, recErr)
			continue
		}

		res, err := d.traced(ctx, trigger, ev, recorded, func(ctx context.Context) (*Result, error) {
			switch {
			case declErr != nil:
				// A pool with no agreed catalog has no definition to record.
				var def *core.TriggerEventDefinition
				if bound != nil {
					var err error
					if def, err = triggers.DefinitionOf(ctx, workflows, trigger); err != nil {
						return nil, err
					}
				}
				detail := declErr.Error()
				if def.Broken() {
					detail = triggers.RefusalDetail(def)
				}
				return d.record(ctx, trigger, source.event, nil, def, core.TriggerEventFailed, detail)
			case specErr != nil:
				return d.record(ctx, trigger, source.event, nil, nil, core.TriggerEventFailed, "trigger config is invalid: "+specErr.Error())
			}
			return d.fire(ctx, workflows, trigger, spec, source.event, source.chain, recorded)
		})
		results, retryable = appendResult(results, retryable, res, err)
	}
	return results, errors.Join(retryable...)
}

// sourceRun is what dispatch reads of the run an event came from: once per
// dispatch, for the first trigger the event concerns.
type sourceRun struct {
	// event is the run event with its end-user mark settled.
	event *core.RunEvent
	chain lineage.Lineage
	// err is a failed read; the run then counts as an end user's.
	err error
}

func (d *Dispatcher) readSourceRun(ctx context.Context, ev *core.RunEvent) *sourceRun {
	// Bounded apart from the dispatch, so a read that hangs leaves time to
	// record that it did.
	ctx, cancel := context.WithTimeout(ctx, sourceReadTimeout)
	defer cancel()
	launched, launchErr := d.reads.GetTriggerEventByChatID(ctx, ev.ChatID)
	chain, err := lineage.Of(ctx, readLaunchEvent{launched, launchErr}, ev.ChatID)
	var mark runevents.EndUserMark
	if launched != nil && runevents.CarriesEndUserMark(launched.Kind) {
		mark = runevents.ReadEndUserMark(launched.Payload)
	}
	if err == nil {
		var own runevents.EndUserMark
		// Asked after the launch event, never before: see endUserRun.
		own, err = d.endUserRun(ctx, ev, errors.Is(launchErr, core.ErrTriggerEventNotFound))
		mark = mark.With(own)
	}
	if err != nil {
		mark = runevents.EndUserMark{Marked: true}
	}
	marked := *ev
	marked.Payload = make(map[string]any, len(ev.Payload)+3)
	maps.Copy(marked.Payload, ev.Payload)
	runevents.WriteEndUserMark(marked.Payload, mark)
	return &sourceRun{event: &marked, chain: chain, err: err}
}

// readLaunchEvent hands lineage.Of the launch event already read.
type readLaunchEvent struct {
	event *core.TriggerEvent
	err   error
}

func (r readLaunchEvent) GetTriggerEventByChatID(context.Context, string) (*core.TriggerEvent, error) {
	return r.event, r.err
}

// endUserRun is the end user ev's own run was for: its stamp, else its chat's.
// The chat is read for an event with no stamp, and for a run with no launch
// event, and a chat that is gone counts as an end user's.
//
// noLaunchEvent says the launch event was looked for and not found. A deleted
// chat takes the link to its launch event with it, so finding the chat after
// that read shows the event was not lost to the chat's delete. It shows nothing
// else: a launch event removed while its chat stays is not seen here.
func (d *Dispatcher) endUserRun(ctx context.Context, ev *core.RunEvent, noLaunchEvent bool) (runevents.EndUserMark, error) {
	_, stamped := ev.Payload[runevents.EndUserRunKey].(bool)
	if stamped && !noLaunchEvent {
		return runevents.ReadEndUserMark(ev.Payload), nil
	}
	chat, err := d.reads.GetChatRow(ctx, ev.ChatID)
	if errors.Is(err, core.ErrChatNotFound) {
		return runevents.EndUserMark{Marked: true}, nil
	}
	if err != nil {
		return runevents.EndUserMark{}, fmt.Errorf("read whose run %s was: %w", ev.ChatID, err)
	}
	if stamped {
		return runevents.ReadEndUserMark(ev.Payload), nil
	}
	return runevents.MarkOfEndUser(ptr.From(chat.EndUserID)), nil
}

// MayReach reports whether Dispatch could fire, or record anything for, any
// of candidates on ev, judged from the trigger rows alone. False means its
// dispatch would match nothing and write nothing, so the relay need not start
// one.
//
// It keeps Dispatch's listing rules and judges ad hoc triggers by their own
// config. An activation always counts as reaching: its row is only a cached
// projection, while Dispatch reads its current declaration (or a prior firing's
// pinned declaration). Rejecting on that projection could permanently discard
// an event after the declaration widens, before reconciliation catches up.
//
// A row that does not parse counts as reaching: Dispatch records a failed
// event for it on every run event, so the owner sees why it never fires.
func MayReach(candidates []*core.Trigger, ev *core.RunEvent) bool {
	for _, trigger := range candidates {
		if !candidate(trigger, ev) {
			continue
		}
		if trigger.WorkflowTrigger != nil && *trigger.WorkflowTrigger != "" {
			return true
		}
		spec, err := SpecOf(trigger)
		if err != nil || spec.Source.Matches(ev.WorkflowName, ev.Outcome) {
			return true
		}
	}
	return false
}

// candidate reports whether trigger is one Dispatch matches ev against: an
// enabled workflow_event trigger of ev's own owner.
func candidate(trigger *core.Trigger, ev *core.RunEvent) bool {
	return trigger.Kind == runevents.TriggerKind && trigger.Enabled && trigger.UserID == ev.UserID
}

// traced runs one trigger's firing for ev as a trigger.fire span
// (triggers.StartFireSpan): each matched trigger's is a trace of its own,
// linked to the dispatch, and a run it launches links to it. recorded non-nil
// is a firing resuming an earlier launch.
func (d *Dispatcher) traced(ctx context.Context, trigger *core.Trigger, ev *core.RunEvent, recorded *core.TriggerEventDefinition, firing func(context.Context) (*Result, error)) (res *Result, err error) {
	ctx, span := triggers.StartFireSpan(ctx, runevents.TriggerEventKind)
	span.Trigger(trigger)
	span.DedupeKey(dedupeKey(trigger.ID, ev.ID))
	// Same owner only (Dispatch), so the source run is the owner's to see.
	span.OriginRunID(ev.ChatID)
	if recorded != nil {
		span.Resumed()
	}
	defer func() {
		if res != nil {
			span.Record(triggers.FireVerdict{Outcome: res.Outcome, Detail: res.Detail, ChatID: res.ChatID})
		}
		span.End(err)
	}()
	return firing(ctx)
}

func appendResult(results []Result, errs []error, res *Result, err error) ([]Result, []error) {
	if res != nil {
		results = append(results, *res)
	}
	if err != nil {
		errs = append(errs, err)
	}
	return results, errs
}

// fire applies the loop guards and the filter to one matching trigger, then
// launches.
//
// recorded is the definition an earlier attempt of this firing launched
// against (recordedFiring), nil for a first attempt. workflows is the
// dispatch's (triggers.ForOneArrival).
func (d *Dispatcher) fire(ctx context.Context, workflows triggers.WorkflowResolver, trigger *core.Trigger, spec Spec, ev *core.RunEvent, chain lineage.Lineage, recorded *core.TriggerEventDefinition) (*Result, error) {
	if recorded != nil {
		// Resuming a recorded launch: spec was read in its snapshot, and the
		// launcher restarts it on the same one (launch.Launcher.startRecorded).
		next := chain.Extend(trigger.ID, ev.ChatID)
		launchEv := d.buildEvent(trigger, ev, next)
		launchEv.Definition = recorded
		scope := triggers.ActivationScope(ctx, d.repo, trigger, spec.Declaration, triggerRoot(launchEv))
		launchSpec, err := d.buildSpec(trigger, ev, launchEv, spec, scope)
		if err != nil {
			return nil, fmt.Errorf("rebuild the recorded launch of trigger %s: %w", trigger.ID, runevents.ErrorFor(ev.Payload, buildFailed, err))
		}
		launchSpec.CatalogPin = recorded.CatalogPin
		return d.launch(ctx, trigger, ev, chain, recorded, launchEv, launchSpec)
	}
	// A creator who left the trigger's org: the first firing to find out
	// records the failure and pauses the trigger (triggers.Firer.Fire).
	left, err := triggers.CreatorLeftOrg(ctx, trigger)
	if err != nil {
		return nil, err
	}
	if left {
		return d.refuseCreatorLeftOrg(ctx, trigger, ev, chain, nil)
	}
	// Which definition this firing resolves rides on its event row; a broken
	// one refuses it before any guard or filter (triggers.Firer.Fire).
	def, err := triggers.DefinitionOf(ctx, workflows, trigger)
	if err != nil {
		return nil, err
	}
	if def.Broken() {
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventFailed, triggers.RefusalDetail(def))
	}
	if def != nil && def.CatalogPin != "" {
		// The declaration this firing runs is the one in the snapshot it
		// recorded and launches on, not the live one it was matched by.
		pinned, err := d.specIn(ctx, triggers.PinnedTo(workflows, def), trigger)
		var declErr *triggers.DeclarationError
		switch {
		case errors.As(err, &declErr):
			return d.record(ctx, trigger, ev, chain, def, core.TriggerEventFailed, declErr.Error())
		case err != nil:
			return nil, fmt.Errorf("resolve trigger %s in its pinned catalog: %w", trigger.ID, err)
		case !pinned.Source.Matches(ev.WorkflowName, ev.Outcome):
			// The definition that would run does not listen to this event.
			return nil, nil
		}
		spec = pinned
	}
	if runevents.IsEndUserRun(ev.Payload) && !spec.Source.EndUserRuns {
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventSkipped, endUserRunSkipped)
	}
	if reason, blocked := chain.Blocked(trigger.ID); blocked {
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventSkipped, reason)
	}

	// An activation that is not set up cannot launch (its run would fail its
	// first input check), and its filter reads the params that are missing.
	if issues := triggers.SetupIssues(spec.Declaration, trigger); len(issues) > 0 {
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventSkipped, triggers.SetupDetail(issues))
	}

	next := chain.Extend(trigger.ID, ev.ChatID)
	launchEv := d.buildEvent(trigger, ev, next)
	launchEv.Definition = def

	// The filter sees exactly what the launched run would see as `trigger`,
	// and the activation it fires for.
	scope := triggers.ActivationScope(ctx, d.repo, trigger, spec.Declaration, triggerRoot(launchEv))
	pass, err := d.filter(spec.Filter, scope)
	if err != nil {
		err = runevents.ErrorFor(ev.Payload, "filter error", fmt.Errorf("filter error: %w", err))
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventFailed, err.Error())
	}
	if !pass {
		reason := "filter did not match"
		if gap := triggers.OwnerIdentityGap(spec.Filter, scope); gap != "" {
			reason += ": " + gap + ". Filter: " + spec.Filter
		}
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventSkipped, reason)
	}

	// Refused, never dropped, and before the pool could wake a machine for
	// it. Saving and switching on refuse this, so only a declaration that
	// gained end_user_runs since reaches it.
	if triggers.MachineForEndUserRun(trigger, ev.Payload) {
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventFailed, runevents.EndUserRunsHaveNoMachine)
	}

	launchSpec, err := d.buildSpec(trigger, ev, launchEv, spec, scope)
	if err != nil {
		err = runevents.ErrorFor(ev.Payload, buildFailed, err)
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventFailed, err.Error())
	}
	if def != nil {
		launchSpec.CatalogPin = def.CatalogPin
	}
	// Only the firer places a run on a pool, and it reads the limit from the
	// pool's own catalog.
	queued := trigger.MachinePoolID != ""
	if !queued {
		if queued, err = triggers.Capped(ctx, triggers.PinnedTo(workflows, def), trigger); err != nil {
			return nil, fmt.Errorf("read the concurrency limit of trigger %s's workflow: %w", trigger.ID, err)
		}
	}
	if queued {
		return d.enqueue(ctx, trigger, ev, next, def)
	}
	return d.launch(ctx, trigger, ev, chain, def, launchEv, launchSpec)
}

// enqueue records a firing of a pool-bound trigger, or of a workflow with a
// concurrency limit, as pending and fires it: it launches now if there is room,
// else waits for a slot, and the redriver or the run that frees one fires it
// again.
func (d *Dispatcher) enqueue(ctx context.Context, trigger *core.Trigger, ev *core.RunEvent, chain lineage.Lineage, def *core.TriggerEventDefinition) (*Result, error) {
	row := d.eventRow(trigger, ev, chain, def, core.TriggerEventPending, "")
	created, err := d.repo.CreateTriggerEvent(ctx, row)
	if err != nil {
		return nil, fmt.Errorf("record the firing of trigger %s for run event %s: %w", trigger.ID, ev.ID, err)
	}
	if !created {
		// A concurrent dispatch recorded it first; its row is the firing.
		if row, err = d.repo.GetTriggerEventByDedupe(ctx, runevents.TriggerEventKind, row.DedupeKey); err != nil {
			return nil, fmt.Errorf("load the firing of trigger %s for run event %s: %w", trigger.ID, ev.ID, err)
		}
	}
	return d.fireRecorded(ctx, trigger, row)
}

// fireRecorded fires a recorded firing. An error whose verdict the firer wrote
// on the row is that verdict; any other is retried.
func (d *Dispatcher) fireRecorded(ctx context.Context, trigger *core.Trigger, row *core.TriggerEvent) (*Result, error) {
	if d.firer == nil {
		return nil, fmt.Errorf("trigger %s has a machine pool or its workflow a concurrency limit, and this dispatcher has no firer to place or count its runs", trigger.ID)
	}
	out, fireErr := d.firer.FireInSpan(ctx, triggers.EventFireInput{TriggerID: trigger.ID, Kind: row.Kind, DedupeKey: row.DedupeKey})
	if fireErr == nil {
		return &Result{TriggerID: trigger.ID, Outcome: core.TriggerEventOutcome(out.Outcome), Detail: out.Reason, ChatID: out.ChatID}, nil
	}
	stored, err := d.repo.GetTriggerEventByDedupe(ctx, row.Kind, row.DedupeKey)
	if err != nil {
		return nil, errors.Join(fireErr, err)
	}
	if stored.Outcome != core.TriggerEventFailed && stored.Outcome != core.TriggerEventSkipped {
		return nil, fireErr
	}
	return &Result{TriggerID: trigger.ID, Outcome: stored.Outcome, Detail: stored.OutcomeDetail}, nil
}

// recordedFiring is the event an earlier attempt of t's firing for ev recorded,
// nil when there is none.
func (d *Dispatcher) recordedFiring(ctx context.Context, t *core.Trigger, ev *core.RunEvent) (*core.TriggerEvent, error) {
	prior, err := d.repo.GetTriggerEventByDedupe(ctx, runevents.TriggerEventKind, dedupeKey(t.ID, ev.ID))
	if errors.Is(err, core.ErrTriggerEventNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load trigger %s's earlier firing for run event %s: %w", t.ID, ev.ID, err)
	}
	return prior, nil
}

// launch starts launchSpec and turns the launcher's answer into the firing's
// result, recording a verdict that can never launch.
func (d *Dispatcher) launch(ctx context.Context, trigger *core.Trigger, ev *core.RunEvent, chain lineage.Lineage, def *core.TriggerEventDefinition, launchEv launch.Event, launchSpec launch.Spec) (*Result, error) {
	if launchSpec.FiringTraceParent == "" {
		// The run links to this firing's span (traced).
		launchSpec.FiringTraceParent = triggers.FireSpanFrom(ctx).TraceParent()
	}
	res, launchErr := d.launcher.Launch(ctx, launchEv, launchSpec)
	switch {
	case launchErr == nil:
		triggers.FireSpanFrom(ctx).Record(triggers.FireVerdict{EventID: res.EventID, RunID: res.RunID})
		return &Result{TriggerID: trigger.ID, Outcome: core.TriggerEventLaunched, ChatID: res.Chat.ID}, nil
	case errors.Is(launchErr, launch.ErrAlreadyLaunched):
		out := &Result{TriggerID: trigger.ID, Outcome: core.TriggerEventLaunched, Detail: "already launched"}
		var already *launch.AlreadyLaunchedError
		if errors.As(launchErr, &already) {
			out.ChatID = already.ChatID
			triggers.FireSpanFrom(ctx).Record(triggers.FireVerdict{EventID: already.EventID})
		}
		return out, nil
	}

	if launch.OwnerLeftOrg(launchErr) {
		return d.refuseCreatorLeftOrg(ctx, trigger, ev, chain, def)
	}
	var validation *launch.ValidationError
	if errors.As(launchErr, &validation) || errors.Is(launchErr, launch.ErrNotFound) {
		// Retrying cannot fix a spec that can never launch; record why.
		return d.record(ctx, trigger, ev, chain, def, core.TriggerEventFailed, runevents.ErrorFor(ev.Payload, launchFailed, launchErr).Error())
	}
	return nil, fmt.Errorf("launch trigger %s for run event %s: %w", trigger.ID, ev.ID, runevents.ErrorFor(ev.Payload, launchFailed, launchErr))
}

// refuseCreatorLeftOrg records a firing whose trigger's creator has left its
// org, pausing the trigger (triggers.AutoPause.Refuse). A pause that could
// not be written is retried, recording nothing.
func (d *Dispatcher) refuseCreatorLeftOrg(ctx context.Context, trigger *core.Trigger, ev *core.RunEvent, chain lineage.Lineage, def *core.TriggerEventDefinition) (*Result, error) {
	outcome, detail, err := d.pause.Refuse(ctx, trigger)
	if err != nil {
		return nil, err
	}
	return d.record(ctx, trigger, ev, chain, def, outcome, detail)
}

// dedupeKey identifies one (trigger, run event) firing.
func dedupeKey(triggerID, runEventID string) string { return triggerID + ":" + runEventID }

// buildEvent is the trigger_events row a launch records: the source run's
// description under payload, plus the chain the loop guard reads.
func (d *Dispatcher) buildEvent(trigger *core.Trigger, ev *core.RunEvent, chain lineage.Lineage) launch.Event {
	payload := make(map[string]any, len(ev.Payload)+3)
	for key, value := range ev.Payload {
		payload[key] = value
	}
	payload["trigger_name"] = trigger.Name
	payload["run_event_id"] = ev.ID
	payload[lineage.PayloadKey] = chain.ToPayload()
	return launch.Event{
		Kind:       runevents.TriggerEventKind,
		TriggerID:  trigger.ID,
		DedupeKey:  dedupeKey(trigger.ID, ev.ID),
		OccurredAt: ev.OccurredAt,
		Payload:    payload,
		Sender:     runSender(ev),
	}
}

// runSender is a workflow event's trigger.sender: the workflow whose run
// reached the outcome (the run itself is trigger.payload.chat_id). The event
// comes from this server's own outbox, scoped to the trigger's owner, so it
// is verified.
func runSender(ev *core.RunEvent) *core.TriggerSender {
	id := ev.WorkflowName
	if id == "" {
		id = ev.ChatID
	}
	return &core.TriggerSender{Kind: core.TriggerSenderKindWorkflow, ID: id, DisplayName: ev.WorkflowName, Verified: true}
}

// triggerRoot is the `trigger` CEL value a run launched from ev sees, built
// by the same code the runtime uses (runtime.TriggerInfo.CELValue).
func triggerRoot(ev launch.Event) map[string]any {
	return triggers.FilterInput{
		Kind:       string(ev.Kind),
		TriggerID:  ev.TriggerID,
		OccurredAt: ev.OccurredAt,
		Payload:    ev.Payload,
		Sender:     ev.Sender,
	}.Root()
}

// buildSpec is what a workflow-event run is: owned by the trigger's user,
// unattended, seeded with the trigger's prompt plus a hidden note saying what
// started it.
func (d *Dispatcher) buildSpec(trigger *core.Trigger, ev *core.RunEvent, launchEv launch.Event, spec Spec, scope triggerspec.Scope) (launch.Spec, error) {
	values, err := triggers.MergeDeclaredInputs(trigger.Params, spec.Inputs, scope)
	if err != nil {
		return launch.Spec{}, fmt.Errorf("the declared trigger's inputs could not be read from this event: %w", err)
	}
	params, err := paramsToProto(values)
	if err != nil {
		return launch.Spec{}, fmt.Errorf("trigger params are not representable: %w", err)
	}
	// The activation's message, else its declaration's prompt rendered for
	// this event (triggers.LaunchPrompt): the same seed every other trigger
	// kind starts from. Reading
	// trigger.Message alone dropped a declared prompt, and the launch then
	// failed with "at least one user message is required".
	prompt, err := triggers.LaunchPrompt(trigger, spec.Declaration, scope)
	if err != nil {
		return launch.Spec{}, err
	}
	return triggers.WorkflowEventSpec(trigger, launchEv.DedupeKey, launchEv.Payload, params, prompt), nil
}

// record writes the trigger_events row for a firing that did NOT launch.
// Launched events are written by the launcher in the chat's transaction.
// The row it writes for an end user's run has none of their words in its
// payload, and a caller whose detail comes from an error passes it through
// runevents.ErrorFor. A firing that was queued first keeps the payload it was
// to launch with.
func (d *Dispatcher) record(
	ctx context.Context,
	trigger *core.Trigger,
	ev *core.RunEvent,
	chain lineage.Lineage,
	def *core.TriggerEventDefinition,
	outcome core.TriggerEventOutcome,
	detail string,
) (*Result, error) {
	row := d.eventRow(trigger, ev, chain, def, outcome, detail)
	if runevents.IsEndUserRun(row.Payload) {
		runevents.DropEndUserWords(row.Payload)
	}
	created, err := d.repo.CreateTriggerEvent(ctx, row)
	if err != nil {
		return nil, fmt.Errorf("record %s event for trigger %s: %w", outcome, trigger.ID, err)
	}
	if !created {
		// A retry, or a concurrent dispatch, already recorded this firing.
		// The stored row is the verdict.
		stored, err := d.repo.GetTriggerEventByDedupe(ctx, runevents.TriggerEventKind, row.DedupeKey)
		if err != nil {
			return nil, fmt.Errorf("load existing event %s: %w", row.DedupeKey, err)
		}
		triggers.FireSpanFrom(ctx).Record(triggers.FireVerdict{EventID: stored.ID})
		out := &Result{TriggerID: trigger.ID, Outcome: stored.Outcome, Detail: stored.OutcomeDetail}
		if stored.ChatID != nil {
			out.ChatID = *stored.ChatID
		}
		return out, nil
	}
	triggers.FireSpanFrom(ctx).Record(triggers.FireVerdict{EventID: row.ID})
	if outcome != core.TriggerEventSkipped {
		logging.WarnContext(ctx, "[workflowevent] trigger did not launch",
			"triggerID", trigger.ID, "runEventID", ev.ID, "outcome", outcome, "detail", detail)
	}
	return &Result{TriggerID: trigger.ID, Outcome: outcome, Detail: detail}, nil
}

// eventRow is the trigger_events row of ev's firing of trigger.
func (d *Dispatcher) eventRow(trigger *core.Trigger, ev *core.RunEvent, chain lineage.Lineage, def *core.TriggerEventDefinition, outcome core.TriggerEventOutcome, detail string) *core.TriggerEvent {
	launchEv := d.buildEvent(trigger, ev, chain)
	return &core.TriggerEvent{
		ID:            uuid.NewString(),
		TriggerID:     &trigger.ID,
		UserID:        trigger.UserID,
		Kind:          runevents.TriggerEventKind,
		DedupeKey:     launchEv.DedupeKey,
		OccurredAt:    ev.OccurredAt,
		Payload:       launchEv.Payload,
		Sender:        launchEv.Sender,
		Outcome:       outcome,
		OutcomeDetail: detail,
		Definition:    def,
		CreatedAt:     d.now().UTC(),
	}
}

func paramsToProto(params map[string]any) (map[string]*structpb.Value, error) {
	if len(params) == 0 {
		return nil, nil
	}
	out := make(map[string]*structpb.Value, len(params))
	for k, v := range params {
		val, err := structpb.NewValue(v)
		if err != nil {
			return nil, fmt.Errorf("param %q: %w", k, err)
		}
		out[k] = val
	}
	return out, nil
}

// Validate checks and canonicalizes a source at write time: every outcome is
// one of finished, failed, blocked (deduplicated, lowercased), and blank
// workflow refs are dropped.
func (s Source) Validate() (Source, error) {
	out := Source{EndUserRuns: s.EndUserRuns}
	seen := map[string]bool{}
	for _, o := range s.Outcomes {
		o = strings.ToLower(strings.TrimSpace(o))
		if !ValidOutcome(o) {
			return Source{}, fmt.Errorf("outcome %q is not one of finished, failed, blocked", o)
		}
		if !seen[o] {
			seen[o] = true
			out.Outcomes = append(out.Outcomes, o)
		}
	}
	for _, ref := range s.Workflows {
		if ref = strings.TrimSpace(ref); ref != "" {
			out.Workflows = append(out.Workflows, ref)
		}
	}
	return out, nil
}
