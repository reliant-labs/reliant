// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/projectfacts"
)

// A declared trigger is retired by marking it `deprecated:` with
// `replaced_by:` naming its replacement in the same workflow (validation
// checks the pair). Its activations keep firing as they are: an activation is
// a person's setup, and nothing they turned on may go BROKEN because a
// workflow moved on. The Upgrader moves each one onto the replacement IN
// PLACE (core.TriggerUpgrade: same row, id, history, machine, params and
// enabled state) once it can follow it, and only then:
//
//   - The replacement must resolve and validate, as a fire would read it.
//   - An integration replacement listens through a connection: one of the
//     owner's own active connections of that integration that the
//     integration's IntegrationReach verifies delivers the replacement's
//     events (for reliant_cloud: a minted token carrying the read scope of
//     every event family it follows, unbound to an environment). An
//     integration with no IntegrationReach is never moved to: a move onto a
//     connection that silently delivers nothing would trade a working alert
//     path for a quiet one, which is worse than BROKEN.
//   - The owner has no activation of the replacement in that project already
//     (two activations of one trigger would run every event twice).
//   - Every input the replacement scopes its events by (match_input) must
//     hold a value: an empty scope follows nothing. A `reliant_cloud.project`
//     input the activation has no value for takes the project's default app
//     (projectfacts.ProjectApps), by the name Reliant Cloud records it under.
//     With several apps and no default, none is picked and not all are.
//
// An activation that cannot follow stays on the deprecated trigger, firing,
// and the console shows the declaration's deprecated text beside it. The
// pass is idempotent: the write is conditional on the row still activating
// the deprecated trigger, so a second replica's pass, or a person's own
// re-activation in between, wins and this one writes nothing.

// UpgradeInterval is how often the Upgrader looks at the activations of
// deprecated triggers: what cannot move now (no connection yet) is looked at
// again this much later, not every reconcile pass, because a verification can
// cost a call to the token authority.
const UpgradeInterval = 10 * time.Minute

// IsDeprecated reports a declared trigger kept only for the activations made
// of it (WorkflowTrigger.deprecated).
func IsDeprecated(wt *reliantv1.WorkflowTrigger) bool {
	return wt != nil && strings.TrimSpace(wt.GetDeprecated()) != ""
}

// IntegrationReach verifies that a connection delivers an integration
// trigger's events: that a poll through it would read every event the
// trigger follows, not a subset its credential happens to be allowed.
type IntegrationReach interface {
	// Reaches reports whether conn, one of userID's connections, delivers
	// every event of cfg. false (with a nil error) is a verdict; an error is
	// a failure to find out, and moves nothing this pass.
	Reaches(ctx context.Context, userID string, conn *core.Connection, cfg core.IntegrationConfig) (bool, error)
}

// UpgradeStore is what the Upgrader reads and writes. Stores satisfies it.
type UpgradeStore interface {
	ListAllWorkflowTriggerActivations(ctx context.Context) ([]*core.Trigger, error)
	GetProject(ctx context.Context, id string) (*core.Project, error)
	// The project's apps, besides its own row.
	projectfacts.AppsStore
	ListUserConnections(ctx context.Context, userID, integrationID string) ([]*core.Connection, error)
	UpgradeTriggerActivation(ctx context.Context, id, from string, up core.TriggerUpgrade) (bool, error)
}

// Upgrader moves activations of deprecated triggers onto their replacements.
type Upgrader struct {
	store     UpgradeStore
	workflows WorkflowResolver
	syncer    ProjectionSyncer
	reach     map[string]IntegrationReach
}

// NewUpgrader builds an Upgrader. reach is keyed by integration id; an
// integration missing from it is never moved onto. syncer may be nil (no
// schedule backend: a polled replacement then has no poll schedule until the
// startup sync).
func NewUpgrader(store UpgradeStore, workflows WorkflowResolver, syncer ProjectionSyncer, reach map[string]IntegrationReach) *Upgrader {
	return &Upgrader{store: store, workflows: workflows, syncer: syncer, reach: reach}
}

// UpgradeReport is what one pass did.
type UpgradeReport struct {
	// Deprecated counts the activations of deprecated triggers seen.
	Deprecated int
	// Upgraded counts those moved onto their replacement.
	Upgraded int
	// Kept counts those left where they are, firing, with why in the log.
	Kept int
}

// UpgradeAll looks at every activation once.
func (u *Upgrader) UpgradeAll(ctx context.Context) (UpgradeReport, error) {
	var report UpgradeReport
	activations, err := u.store.ListAllWorkflowTriggerActivations(ctx)
	if err != nil {
		return report, fmt.Errorf("list activations: %w", err)
	}
	workflows := NewCachedWorkflows(oneFire(u.workflows))
	// Which declared triggers each owner already activates, per project and
	// workflow: a setup that has the replacement too is not given a second
	// activation of it (the deprecated one stays, and says so).
	type slot struct{ user, project, workflow, trigger string }
	has := map[slot]bool{}
	for _, t := range activations {
		if t.WorkflowTrigger != nil {
			has[slot{t.UserID, t.ProjectID, t.Workflow, *t.WorkflowTrigger}] = true
		}
	}
	var errs []error
	for _, t := range activations {
		if t.WorkflowTrigger == nil || *t.WorkflowTrigger == "" {
			continue
		}
		wf, err := resolveTriggerWorkflow(ctx, workflows, t)
		if err != nil {
			continue // a broken activation is the reconciler's and its health's to report
		}
		old := FindDeclaredTrigger(wf, *t.WorkflowTrigger)
		if !IsDeprecated(old) || strings.TrimSpace(old.GetReplacedBy()) == "" {
			// Converge current activations too: a previous pass may have
			// committed adoption but failed to create its poll schedule.
			// Sync is idempotent and must not depend on projection changes.
			if u.syncer != nil && syncs(t.Kind) {
				if err := u.syncer.Sync(ctx, t.ID); err != nil {
					errs = append(errs, fmt.Errorf("trigger %s: converge its schedule: %w", t.ID, err))
				}
			}
			continue
		}
		report.Deprecated++
		if has[slot{t.UserID, t.ProjectID, t.Workflow, strings.TrimSpace(old.GetReplacedBy())}] {
			report.Kept++
			logging.DebugContext(ctx, "an activation of a deprecated trigger stays on it: its setup already activates the replacement",
				"trigger_id", t.ID, "workflow", t.Workflow, "trigger", *t.WorkflowTrigger)
			continue
		}
		up, why, err := u.plan(ctx, wf, old, t)
		if err != nil {
			errs = append(errs, fmt.Errorf("trigger %s: %w", t.ID, err))
			continue
		}
		if up == nil {
			report.Kept++
			logging.DebugContext(ctx, "an activation of a deprecated trigger stays on it", "trigger_id", t.ID,
				"workflow", t.Workflow, "trigger", *t.WorkflowTrigger, "why", why)
			continue
		}
		moved, err := u.store.UpgradeTriggerActivation(ctx, t.ID, *t.WorkflowTrigger, *up)
		if err != nil {
			errs = append(errs, fmt.Errorf("trigger %s: move onto %s: %w", t.ID, up.WorkflowTrigger, err))
			continue
		}
		if !moved {
			continue // re-activated or moved by another pass meanwhile
		}
		report.Upgraded++
		has[slot{t.UserID, t.ProjectID, t.Workflow, up.WorkflowTrigger}] = true
		logging.InfoContext(ctx, "moved an activation of a deprecated trigger onto its replacement", "trigger_id", t.ID,
			"workflow", t.Workflow, "from", *t.WorkflowTrigger, "to", up.WorkflowTrigger, "kind", string(up.Kind))
		if u.syncer != nil && syncs(up.Kind) {
			if err := u.syncer.Sync(ctx, t.ID); err != nil {
				errs = append(errs, fmt.Errorf("trigger %s: converge its schedule after the move: %w", t.ID, err))
			}
		}
	}
	return report, errors.Join(errs...)
}

// plan is the move of t off old onto its replacement, or nil and why t
// cannot follow it yet.
func (u *Upgrader) plan(ctx context.Context, wf *reliantv1.Workflow, old *reliantv1.WorkflowTrigger, t *core.Trigger) (*core.TriggerUpgrade, string, error) {
	name := strings.TrimSpace(old.GetReplacedBy())
	if IsDeprecated(FindDeclaredTrigger(wf, name)) {
		return nil, fmt.Sprintf("its replacement %q is deprecated too", name), nil
	}
	// The replacement as this activation would follow it: the same checks a
	// fire makes, with the row's kind and config set to the replacement's.
	probe := *t
	probe.WorkflowTrigger = &name
	probe.Kind = ""
	probe.Config = nil
	decl, err := DeclarationIn(wf, &probe)
	if err != nil {
		return nil, "its replacement cannot be used: " + err.Error(), nil
	}

	params := make(map[string]any, len(t.Params)+1)
	for k, v := range t.Params {
		params[k] = v
	}
	up := &core.TriggerUpgrade{ExpectedUpdatedAt: t.UpdatedAt, WorkflowTrigger: name, Kind: decl.Source.Kind}

	if decl.Source.Kind == core.TriggerKindIntegration {
		var cfg core.IntegrationConfig
		if err := json.Unmarshal(decl.Source.Config, &cfg); err != nil {
			return nil, "its replacement's source does not parse", nil
		}
		if why, err := u.scopeParams(ctx, t, decl, cfg, params); why != "" || err != nil {
			return nil, why, err
		}
		conn, why, err := u.connection(ctx, t.UserID, cfg)
		if conn == nil || err != nil {
			return nil, why, err
		}
		up.ConnectionID = conn.ID
	}
	up.Params = params
	up.Projection = decl.Projection(params)
	up.Projection.Config = core.CarryActivationConfig(t.Config, up.Projection.Config)
	return up, "", nil
}

// scopeParams fills params with what the replacement's match_input inputs
// need, or says why they cannot be filled.
func (u *Upgrader) scopeParams(ctx context.Context, t *core.Trigger, decl *Declaration, cfg core.IntegrationConfig, params map[string]any) (string, error) {
	for _, input := range cfg.MatchInput {
		if len(scopeValues(decl.activationParams(params)[input])) > 0 {
			continue
		}
		in := decl.WorkflowInputs[input]
		if in.GetType() != "reliant_cloud.project" {
			return fmt.Sprintf("its replacement is scoped by input %q, which the activation does not set", input), nil
		}
		project, err := u.store.GetProject(ctx, t.ProjectID)
		if err != nil {
			return "", fmt.Errorf("read its project: %w", err)
		}
		apps, err := projectfacts.ProjectApps(ctx, u.store, project)
		switch {
		case apps.Default != "":
		case apps.Choice() != "":
			return fmt.Sprintf("%s in the automation's %q input.", apps.Choice(), input), nil
		case err != nil:
			return "", err
		default:
			return "its project has no app to follow", nil
		}
		if in.GetIntegrationInput().GetMulti() {
			params[input] = []any{apps.Default}
		} else {
			params[input] = apps.Default
		}
	}
	return "", nil
}

// connection is the owner's connection the replacement listens through: an
// active one of theirs that the integration verifies delivers cfg's events,
// their default first, else the oldest.
func (u *Upgrader) connection(ctx context.Context, userID string, cfg core.IntegrationConfig) (*core.Connection, string, error) {
	reach := u.reach[cfg.Integration]
	if reach == nil {
		return nil, fmt.Sprintf("this deployment cannot verify a %s connection, so it never moves an activation onto one", cfg.Integration), nil
	}
	conns, err := u.store.ListUserConnections(ctx, userID, cfg.Integration)
	if err != nil {
		return nil, "", fmt.Errorf("list the owner's %s connections: %w", cfg.Integration, err)
	}
	var found *core.Connection
	for _, c := range conns {
		if c.Status != core.ConnectionStatusActive {
			continue
		}
		ok, err := reach.Reaches(ctx, userID, c, cfg)
		if err != nil {
			return nil, "", fmt.Errorf("verify connection %s: %w", c.ID, err)
		}
		if !ok {
			continue
		}
		if c.IsDefault {
			return c, "", nil
		}
		if found == nil {
			found = c
		}
	}
	if found == nil {
		return nil, fmt.Sprintf("its owner has no %s connection verified to deliver its events", cfg.Integration), nil
	}
	return found, "", nil
}
