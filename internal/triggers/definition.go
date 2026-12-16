// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

// DefinitionReader is a WorkflowResolver that can also say WHICH definition a
// trigger's runs resolve to now: the file, its version, the machine and git
// state it was synced from, and why it cannot run when it cannot. It reads
// the live catalog, for display (the inbox). LaunchWorkflows and
// CachedWorkflows over it are DefinitionReaders.
type DefinitionReader interface {
	TriggerDefinition(ctx context.Context, t *core.Trigger) (*core.TriggerEventDefinition, error)
}

// FiringDefinitionReader is what a firing decides against: it pins the
// catalog as it is now (db.Repo.PinProjectCatalog) and describes the
// definition t resolves to in that snapshot, carrying the pin
// (TriggerEventDefinition.CatalogPin). The firing then reads its declaration
// through PinnedTo and launches on the pin (launch.Spec.CatalogPin), so the
// definition it records is the definition that runs, whatever a machine
// pushes in between. LaunchWorkflows is one.
type FiringDefinitionReader interface {
	FiringDefinition(ctx context.Context, t *core.Trigger) (*core.TriggerEventDefinition, error)
}

// catalogPinner snapshots a project's catalog (db.Repo.PinProjectCatalog).
type catalogPinner interface {
	PinProjectCatalog(ctx context.Context, scope db.CatalogPinScope) (string, error)
}

// workflowProvenanceStore says which machine's copy of a project workflow is
// which (catalogreads.Catalog.ProjectWorkflowProvenance).
type workflowProvenanceStore interface {
	ProjectWorkflowProvenance(ctx context.Context, projectID string) ([]config.WorkflowProvenance, error)
}

var (
	_ DefinitionReader       = LaunchWorkflows{}
	_ FiringDefinitionReader = LaunchWorkflows{}
	_ DefinitionReader       = (*CachedWorkflows)(nil)
)

// TriggerDefinition implements DefinitionReader.
func (w LaunchWorkflows) TriggerDefinition(ctx context.Context, t *core.Trigger) (*core.TriggerEventDefinition, error) {
	return describeDefinition(ctx, w.Repo, w, t, w.CatalogPin)
}

// FiringDefinition implements FiringDefinitionReader. A store that cannot
// snapshot the catalog describes the live one and leaves the pin empty.
func (w LaunchWorkflows) FiringDefinition(ctx context.Context, t *core.Trigger) (*core.TriggerEventDefinition, error) {
	if t == nil || t.Workflow == "" {
		return nil, nil
	}
	pin := w.CatalogPin
	pinner := w.Pinner
	if pinner == nil {
		pinner, _ = w.Repo.(catalogPinner)
	}
	if pinner != nil && pin == "" && t.ProjectID != "" {
		p, err := pinner.PinProjectCatalog(ctx, db.CatalogPinScope{ProjectID: t.ProjectID, DaemonID: catalogMachine(t), UserID: t.UserID})
		if err != nil {
			return nil, &workflowsource.StoreError{Err: fmt.Errorf("pin the workflow catalog trigger %s fires against: %w", t.ID, err)}
		}
		pin = p
	}
	pinned := w
	pinned.CatalogPin = pin
	return describeDefinition(ctx, w.Repo, pinned, t, pin)
}

// PinnedTo is workflows reading the catalog snapshot def was described in,
// so a firing's declaration, capacity and launch read the definition it
// recorded. workflows unchanged when there is no pin, or it cannot be bound.
func PinnedTo(workflows WorkflowResolver, def *core.TriggerEventDefinition) WorkflowResolver {
	lw, ok := workflows.(LaunchWorkflows)
	if !ok || def == nil || def.CatalogPin == "" {
		return workflows
	}
	lw.CatalogPin = def.CatalogPin
	return lw
}

// firingWorkflows is what a fire reads after its definition: the snapshot
// def was described in (PinnedTo), each workflow resolved and validated once
// for the rest of the fire (CachedWorkflows) — its declaration, its check and
// its capacity policy all resolve the same one. Nil when workflows is.
func firingWorkflows(workflows WorkflowResolver, def *core.TriggerEventDefinition) WorkflowResolver {
	pinned := PinnedTo(workflows, def)
	if pinned == nil {
		return nil
	}
	return NewCachedWorkflows(pinned)
}

// tracedFiringDefinition is firingDefinition in a span: describing and
// validating the definition is mostly CPU (parsing and validating the
// workflow tree), which a trace otherwise shows only as a gap between the
// catalog reads.
func tracedFiringDefinition(ctx context.Context, workflows WorkflowResolver, t *core.Trigger, recorded *core.TriggerEvent, resuming bool) (*core.TriggerEventDefinition, error) {
	ctx, span := otel.Tracer("reliant.triggers").Start(ctx, "triggers.firingDefinition",
		trace.WithAttributes(attribute.String("trigger.id", t.ID), attribute.Bool("trigger.resuming", resuming)))
	defer span.End()
	def, err := firingDefinition(ctx, workflows, t, recorded, resuming)
	if err != nil {
		span.RecordError(err)
	}
	return def, err
}

// TriggerDefinition implements DefinitionReader, once per workflow, project
// and machine for the life of the cache (a list of fifty activations of one
// workflow describes and validates it once).
func (c *CachedWorkflows) TriggerDefinition(ctx context.Context, t *core.Trigger) (*core.TriggerEventDefinition, error) {
	if t == nil {
		return nil, nil
	}
	key := [4]string{t.UserID, t.Workflow, t.ProjectID, catalogMachine(t)}
	if hit, ok := c.defs[key]; ok {
		return hit.def, hit.err
	}
	var (
		def *core.TriggerEventDefinition
		err error
	)
	switch inner := c.inner.(type) {
	case LaunchWorkflows:
		def, err = describeDefinition(ctx, inner.Repo, c, t, inner.CatalogPin)
	case DefinitionReader:
		def, err = inner.TriggerDefinition(ctx, t)
	}
	c.defs[key] = cachedDefinition{def: def, err: err}
	return def, err
}

// BrokenDefinition is the broken definition t's firings are refused against,
// or nil when its workflow resolves and validates (or is not a file: a miss,
// a builtin). It resolves through workflows' cache first, so a healthy
// trigger costs no more than the resolution its health already makes; only a
// failing one is described. An error is a failure to read.
func BrokenDefinition(ctx context.Context, workflows *CachedWorkflows, t *core.Trigger) (*core.TriggerEventDefinition, error) {
	if t == nil || t.Workflow == "" {
		return nil, nil
	}
	if _, err := resolveTriggerWorkflow(ctx, workflows, t); err == nil {
		return nil, nil
	} else if retryableRead(err) {
		return nil, err
	}
	def, err := workflows.TriggerDefinition(ctx, t)
	if err != nil || !def.Broken() {
		return nil, err
	}
	return def, nil
}

// DefinitionOf is the definition t's firing resolves, pinned
// (FiringDefinitionReader) when workflows can pin, nil when workflows cannot
// say at all. An error is a failure to READ, which a retry can fix. Every
// firing path records it, refuses a Broken one, and reads the rest of the
// firing through PinnedTo.
func DefinitionOf(ctx context.Context, workflows WorkflowResolver, t *core.Trigger) (*core.TriggerEventDefinition, error) {
	if t == nil {
		return nil, nil
	}
	var (
		def *core.TriggerEventDefinition
		err error
	)
	switch reader := workflows.(type) {
	case FiringDefinitionReader:
		def, err = reader.FiringDefinition(ctx, t)
	case DefinitionReader:
		def, err = reader.TriggerDefinition(ctx, t)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the definition of trigger %s's workflow %q: %w", t.ID, t.Workflow, err)
	}
	return def, nil
}

// firingDefinition is the definition a fire decides against: the one its
// event already recorded when the fire is resuming a launch (a retry after the
// chat committed but the run did not start), so the retry reads, admits and
// starts the snapshot the event names rather than whatever was pushed since;
// else the definition as it is now (DefinitionOf).
func firingDefinition(ctx context.Context, workflows WorkflowResolver, t *core.Trigger, recorded *core.TriggerEvent, resuming bool) (*core.TriggerEventDefinition, error) {
	if resuming && recorded != nil && recorded.Definition != nil {
		return recorded.Definition, nil
	}
	return DefinitionOf(ctx, workflows, t)
}

// catalogMachine is the machine whose catalog t's runs read: its own
// machine, or for a pool-bound trigger the member bindPoolCatalog chose as
// holding the pool's agreed catalog; "" for the union.
func catalogMachine(t *core.Trigger) string {
	if t.DaemonID != "" {
		return t.DaemonID
	}
	return t.CatalogDaemonID
}

// RefusalDetail is the recorded outcome of a firing refused because its
// definition is broken: which version of which file, from where, and why.
func RefusalDetail(def *core.TriggerEventDefinition) string {
	return fmt.Sprintf("refused: the newest definition of workflow %q, %s, cannot run, and no older version runs in its place: %s",
		def.Workflow, def.Describe(), def.Error)
}

// describeDefinition resolves t's workflow as its runs do (the automation
// precedence, on its machine, in the catalog snapshot pin when set) and says
// which definition that is, validating it through validate, which must read
// the same catalog. store reads the catalogs.
func describeDefinition(ctx context.Context, store launch.WorkflowResolver, validate WorkflowResolver, t *core.Trigger, pin string) (*core.TriggerEventDefinition, error) {
	if t == nil || t.Workflow == "" {
		// The owner's default workflow, resolved by the launcher: nothing
		// the trigger names to describe.
		return nil, nil
	}
	def := &core.TriggerEventDefinition{Workflow: t.Workflow, CatalogPin: pin}
	scope := launch.AutomationScope(t.UserID, t.ProjectID, catalogMachine(t))
	scope.CatalogPin = pin
	desc, err := launch.DescribeRunWorkflow(ctx, store, scope, t.Workflow)
	if err != nil {
		if retryableRead(err) {
			return nil, err
		}
		def.Error = err.Error()
		var fileErr *workflowref.FileError
		if errors.As(err, &fileErr) && fileErr.Path != "" {
			def.Source = string(workflowref.SourceProject)
			def.Path = fileErr.Path
			def.ContentHash = config.DefinitionHash(fileErr.Content)
			attributeMachine(ctx, store, t, def, pin)
		}
		return def, nil
	}
	def.Source = string(desc.Source)
	def.ContentHash = config.DefinitionHash(desc.YAML)
	if desc.Source == workflowref.SourceProject {
		def.Path = workflowref.ProjectRelative(desc.Path)
		attributeMachine(ctx, store, t, def, pin)
	}
	// What resolves must also validate, children included: the same gate
	// the launch applies, so a definition that parses but cannot run is
	// refused as broken too.
	if _, err := resolveTriggerWorkflow(ctx, validate, t); err != nil {
		if retryableRead(err) {
			return nil, err
		}
		def.Error = err.Error()
	}
	return def, nil
}

// retryableRead reports a failure to read a workflow, as opposed to a
// verdict about it.
func retryableRead(err error) bool {
	var storeErr *workflowsource.StoreError
	return errors.As(err, &storeErr) || isRetryableLookup(err)
}

// attributeMachine fills in which machine's copy of def.Path was read and the
// git state it was synced at.
//
// A pinned definition (pin set) is attributed from its snapshot alone: the
// machine whose catalog was pinned and the git state read with it in one row
// (db.PinnedCatalog), so a push after the pin can never re-stamp it. A union
// snapshot names no machine. A live definition is attributed only to t's own
// machine's copy, and only when that copy is the version that resolved: it is
// never another machine's copy of the same bytes.
//
// A machine that cannot be named leaves the fields empty: provenance is
// evidence, and a failure to read it never decides a firing.
func attributeMachine(ctx context.Context, store any, t *core.Trigger, def *core.TriggerEventDefinition, pin string) {
	if pin != "" {
		attributePinned(ctx, store, t, def, pin)
		return
	}
	provenance, ok := store.(workflowProvenanceStore)
	machine := catalogMachine(t)
	if !ok || t.ProjectID == "" || machine == "" {
		return
	}
	copies, err := provenance.ProjectWorkflowProvenance(ctx, t.ProjectID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read which machine synced a trigger's workflow; recording the definition without it",
			"trigger_id", t.ID, "path", def.Path, "error", err)
		return
	}
	for i := range copies {
		c := &copies[i]
		if c.DaemonID != machine || c.RelativePath != def.Path || c.ContentHash != def.ContentHash {
			continue
		}
		def.DaemonID, def.Machine = c.DaemonID, c.Machine
		if def.Machine == "" {
			def.Machine = c.DaemonID
		}
		if c.Repo != nil {
			def.Repo, def.Branch, def.Commit, def.Dirty = c.Repo.Repo, c.Repo.Branch, c.Repo.Commit, c.Repo.Dirty
		}
		return
	}
}

// machineNamer names a machine for display (catalogreads.Catalog.MachineDisplayName).
type machineNamer interface {
	MachineDisplayName(ctx context.Context, daemonID string) string
}

// attributePinned is attributeMachine for a definition read in snapshot pin.
func attributePinned(ctx context.Context, store any, t *core.Trigger, def *core.TriggerEventDefinition, pin string) {
	pinned, ok := store.(workflowsource.PinnedStore)
	if !ok {
		return
	}
	catalog, found, err := pinned.GetPinnedProjectCatalog(ctx, pin)
	if err != nil || !found {
		logging.WarnContext(ctx, "Could not read the pinned catalog a trigger fired against; recording the definition without its machine",
			"trigger_id", t.ID, "catalog_pin", pin, "error", err)
		return
	}
	if catalog.DaemonID == "" {
		return
	}
	def.DaemonID, def.Machine = catalog.DaemonID, catalog.DaemonID
	if namer, ok := store.(machineNamer); ok {
		if name := namer.MachineDisplayName(ctx, catalog.DaemonID); name != "" {
			def.Machine = name
		}
	}
	if s := config.RepoStateFor(catalog.RepoStates, def.Path); s != nil {
		def.Repo, def.Branch, def.Commit, def.Dirty = s.Repo, s.Branch, s.Commit, s.Dirty
	}
}
