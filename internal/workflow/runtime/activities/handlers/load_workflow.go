// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/chatviews"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/preset"
	cfg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// LoadWorkflowInput is defined in activities/types: this activity runs as a
// LOCAL activity (runtime.executeBookkeeping), whose input must already be
// the registered parameter type, so the workflow names it too.
type LoadWorkflowInput = types.LoadWorkflowInput

// LoadWorkflowOutput contains both the raw YAML and validated workflow
// The raw YAML is needed for runtime template resolution with actual inputs
type LoadWorkflowOutput struct {
	YAML         []byte `json:"yaml"`          // Raw YAML bytes for template resolution
	WorkflowJSON []byte `json:"workflow_json"` // Placeholder-resolved workflow JSON for validation
	HasTemplates bool   `json:"has_templates"` // Whether workflow contains unresolved templates
	// CatalogPin is the project catalog this load resolved against: the
	// input's, or the one it pinned. The runtime carries it to every later
	// load of the run.
	CatalogPin string `json:"catalog_pin,omitempty"`
	// ProjectDefinition attests to the original bytes from which this load
	// parsed the workflow, not the re-marshaled YAML used by the evaluator.
	ProjectDefinition *types.ProjectDefinition `json:"project_definition,omitempty"`
	// WorkflowSource is where the run's definitions come from, from a root
	// load (LoadWorkflowInput.Root): the runtime records it on the run with
	// its "started" status (WorkflowStatusInput.WorkflowSource). nil from any
	// other load, or when it could not be described.
	WorkflowSource *db.RunWorkflowSource `json:"workflow_source,omitempty"`
	// OrgID is the org of the run's chat, as the worker stamps it on every
	// span of the run (the run-scope interceptor's chat-owner lookup): the
	// workflow names its own span with it (runtime.nameRunOrg), which it
	// cannot look up itself. Telemetry only; empty when the chat has none,
	// or from a worker that predates it.
	OrgID string `json:"org_id,omitempty"`
	// OwnerUserID is the user who owns the run's chat (chat.UserID): tools
	// that act as the user act as them, so the run holds only their session
	// (runtime.runSession). Empty when the chat could not be read.
	OwnerUserID string `json:"owner_user_id,omitempty"`
	// EngineMetered reports that OrgID has Reliant Engine on, so the run's
	// node executions are reported for billing (RunAttribution). Decided by
	// a root load only, once: the workflow reads it from this recorded
	// result, so a replay never asks again. False when the switch says off,
	// fails, or the run has no org, and from a worker that predates it.
	EngineMetered bool `json:"engine_metered,omitempty"`
	// EndUserID is the Engine end user the run is for (its chat's
	// end_user_id, which every run of the chat inherits), from a root load;
	// empty when the run is for none.
	EndUserID string `json:"end_user_id,omitempty"`
	// EndUserInputs is where the run of a chat with an end user got its start
	// inputs (types.EndUserInputsFromApp or FromElsewhere), from a root load.
	// A run started from an end user's run says FromElsewhere with no
	// EndUserID. Set at all, it limits the run as an end user's.
	EndUserInputs string `json:"end_user_inputs,omitempty"`
	// EngineAppID is the Engine app (service-account user) that started the
	// run through reliant.engine.v1's StartRun (its chat's engine_app_id),
	// from a root load; empty for a run a person started.
	EngineAppID string `json:"engine_app_id,omitempty"`
}

// LoadWorkflowActivity loads a workflow definition from the filesystem
type LoadWorkflowActivity struct {
	repo LoadWorkflowStore
	rows ProjectWorktreeReader
	// engine decides EngineMetered on a root load; nil is Engine off.
	engine EngineSwitch
	// sources marks a run whose later load shadowed a same-named definition
	// (WithSources); nil marks nothing.
	sources RunSourceStore
	// chatRows reads the chat's own row for its Engine app (WithChatRows);
	// nil leaves every run unattributed to an app.
	chatRows ChatRowReader
	// starts reads how a chat was started (WithChatStarts); nil leaves an end
	// user's run with no input counted as the app's.
	starts ChatStartReader
	// launches reads whether the chat's run was started from an end user's
	// run (WithLaunchEvents); nil reads none as such.
	launches runevents.LaunchEvents
	limits   *launchLimits
}

// WithLaunchEvents sets where a root load reads whether the run was started
// from an end user's run, which limits it as an end user's.
func (a *LoadWorkflowActivity) WithLaunchEvents(launches runevents.LaunchEvents) *LoadWorkflowActivity {
	a.launches, a.limits = launches, newLaunchLimits(chatviews.Of(a.repo))
	return a
}

// WithEngineSwitch sets the switch a root load asks whether the run's org
// has Engine on (LoadWorkflowOutput.EngineMetered). nil leaves Engine off.
func (a *LoadWorkflowActivity) WithEngineSwitch(s EngineSwitch) *LoadWorkflowActivity {
	a.engine = s
	return a
}

// NewLoadWorkflowActivity creates a new LoadWorkflow activity
func NewLoadWorkflowActivity(repo LoadWorkflowStore, rows ProjectWorktreeReader) *LoadWorkflowActivity {
	return &LoadWorkflowActivity{repo: repo, rows: rows}
}

// WithSources records on the run when a definition it loads after its root
// shadows a same-named one. Without it (a scenario's, a test's) nothing is
// recorded.
func (a *LoadWorkflowActivity) WithSources(sources RunSourceStore) *LoadWorkflowActivity {
	a.sources = sources
	return a
}

// WithChatRows sets where a load reads the chat's own row, for the Engine app
// that started it (chats.engine_app_id). Without it (a scenario's, a test's)
// no run is attributed to an app.
func (a *LoadWorkflowActivity) WithChatRows(rows ChatRowReader) *LoadWorkflowActivity {
	a.chatRows = rows
	return a
}

// Name returns the activity name
func (a *LoadWorkflowActivity) Name() string {
	return "ActivityLoadWorkflow"
}

// DisplayName returns human-readable name for UI
func (a *LoadWorkflowActivity) DisplayName() string {
	return "Load Workflow"
}

// Description returns what the activity does
func (a *LoadWorkflowActivity) Description() string {
	return "Load a workflow definition from the database or filesystem"
}

// Category returns the activity category for UI grouping
func (a *LoadWorkflowActivity) Category() schema.ActivityCategory {
	return schema.CategoryWorkflowManagement
}

// loadedWorkflow holds parsed workflow data with template metadata.
type loadedWorkflow struct {
	Workflow          *reliantv1.Workflow
	HasTemplates      bool
	ProjectDefinition *types.ProjectDefinition
	// Source is where the ref resolved, and ContentHash the hash of the
	// definition's raw bytes (config.DefinitionHash): the root's, for the
	// run's workflow source.
	Source      workflowref.Source
	ContentHash string
	// Shadowed is the same-named definition the ref's precedence passed over
	// (workflowref.Resolved.Shadowed), "" when there was none.
	Shadowed string
	// Resolved is the resolution this was loaded from: its YAML is the exact
	// buffer that was parsed into Workflow and hashed into ContentHash.
	Resolved *workflowref.Resolved
}

// Execute loads a workflow definition from DB (or embedded builtins) and returns both raw YAML and validated JSON.
func (a *LoadWorkflowActivity) Execute(ctx context.Context, input LoadWorkflowInput) (*LoadWorkflowOutput, error) {
	if input.WorkflowName == "" {
		return nil, fmt.Errorf("workflow name cannot be empty - check that the workflow name is being set correctly when creating the workflow")
	}

	wfCtx, err := a.resolveWorkflowContext(ctx, input.ChatID)
	if err != nil {
		// A root load takes from the chat whom the run is for, so one that
		// could not read its chat fails and is retried. With no chat to
		// read, there is nothing to take here; where launches are read, the
		// root load then fails further on, since nothing says how the run was
		// launched. A later load resolves refs alone.
		if input.Root && input.ChatID != "" && a.repo != nil && !errors.Is(err, core.ErrChatNotFound) {
			// The cause can quote the database, and this error's words
			// reach the chat.
			logging.WarnContext(ctx, "could not read the run's chat", "chat_id", input.ChatID, "error", err)
			return nil, svcerr.WithCause(errors.New("load workflow: could not read the run's chat"), err)
		}
		wfCtx = &workflowContext{}
	}
	if err := a.pinCatalog(ctx, wfCtx, input.CatalogPin); err != nil {
		return nil, err
	}

	yamlData, loaded, err := a.loadWorkflowByNameWithRaw(ctx, input.WorkflowName, wfCtx)
	if err != nil {
		return nil, err
	}

	// Validate workflow tree
	wfLoader := a.createWorkflowLoader(ctx, wfCtx)

	validateOpts := &validation.ValidationOptions{
		WorkflowLoader:       wfLoader,
		CanonicalWorkflowRef: input.WorkflowName,
	}
	if wfCtx.projectID != "" {
		validateOpts.PresetLoader = a.createPresetLoader(ctx, wfCtx)
	}

	validationResult := validation.StaticAnalysisWithOptions(loaded.Workflow, validateOpts)
	if validationResult != nil && validationResult.HasErrors() {
		// A child or preset the loaders could not READ is not one the tree
		// lacks: retry the load rather than fail the run as invalid.
		if unreadable := wfCtx.readFailure(ctx); unreadable != nil {
			return nil, fmt.Errorf("workflow %s: %w", input.WorkflowName, unreadable)
		}
		return nil, fmt.Errorf("workflow tree validation failed for %s:\n%s", input.WorkflowName, validationResult.Error())
	}

	// A project definition standing in for a same-named account workflow, on
	// any load after the root's, is on the run before this load returns: no
	// step of it can then resolve a secret without the guard seeing it. A
	// failure is the load's failure (retried, then the run fails) rather than
	// a log line, because a run that cannot say what it loaded cannot be
	// trusted with secrets.
	if !input.Root && input.WorkflowID != "" {
		if err := a.markShadowedLoad(ctx, input, loaded); err != nil {
			return nil, err
		}
	}

	// Convert proto to JSON
	jsonData, err := protojson.Marshal(loaded.Workflow)
	if err != nil {
		// Fall back to standard JSON if protojson fails
		jsonData, err = json.Marshal(loaded.Workflow)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal workflow to JSON: %w", err)
		}
	}

	out := &LoadWorkflowOutput{
		YAML:              yamlData,
		WorkflowJSON:      jsonData,
		HasTemplates:      loaded.HasTemplates,
		CatalogPin:        wfCtx.catalogPin,
		ProjectDefinition: loaded.ProjectDefinition,
		OrgID:             telemetry.RunScopeFromContext(ctx).OrgID,
		OwnerUserID:       wfCtx.userID, // workflowsource.ChatOptions: chat.UserID
	}
	if input.Root {
		// Provenance, not resolution, which the pin already governs: a
		// source that cannot be described is logged and the run goes on.
		// What is known of it is still sent, with no closure digest: the
		// row may hold an earlier run's digest (a retried or restarted
		// start), and recording this one overwrites it, where sending
		// nothing would leave it standing over these definitions.
		src, err := a.describeWorkflowSource(ctx, input, wfCtx, loaded)
		if err != nil {
			logging.WarnContext(ctx, "could not describe the run's workflow source; its loads still read the pinned catalog",
				"workflow_name", input.WorkflowName, "catalog_pin", wfCtx.catalogPin, "error", err)
			src.Root.ClosureDigest = ""
		}
		out.WorkflowSource = &src
		out.EngineMetered, err = a.engineMetered(ctx, out.OrgID)
		if err != nil {
			return nil, err
		}
		out.EndUserID, out.EngineAppID = wfCtx.endUserID, wfCtx.engineAppID
		out.EndUserInputs, err = a.endUserInputs(ctx, input.ChatID, wfCtx)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// markShadowedLoad records on the run that a definition it loaded after its
// root was a project file that shadowed a same-named account workflow. Only
// a project source can: an account workflow that passed over a project file is
// what a secret allowed to the name expects. A store that cannot record (a
// scenario's, a test's) records nothing, as the root's record does.
func (a *LoadWorkflowActivity) markShadowedLoad(ctx context.Context, input LoadWorkflowInput, loaded *loadedWorkflow) error {
	if loaded.Source != workflowref.SourceProject || loaded.Shadowed == "" {
		return nil
	}
	if a.sources == nil {
		return nil
	}
	if err := a.sources.MarkWorkflowShadowedChildren(ctx, input.WorkflowID); err != nil {
		return fmt.Errorf("record that workflow %q shadows %s for run %s: %w", input.WorkflowName, loaded.Shadowed, input.WorkflowID, err)
	}
	return nil
}

// engineMetered distinguishes a disabled entitlement from an unavailable
// answer: an outage must retry the root load, never pin an unmetered run.
func (a *LoadWorkflowActivity) engineMetered(ctx context.Context, orgID string) (bool, error) {
	if a.engine == nil || orgID == "" {
		return false, nil
	}
	on, err := a.engine.EngineEnabled(ctx, orgID)
	if err != nil {
		return false, fmt.Errorf("read Engine entitlement: %w", err)
	}
	return on, nil
}

// pinCatalog sets the project catalog this load resolves against: pin, the
// run's, when it has one; else the catalog as it is now on the run's
// machine, stored so the rest of the run reads the same one.
func (a *LoadWorkflowActivity) pinCatalog(ctx context.Context, wfCtx *workflowContext, pin string) error {
	if pin != "" || wfCtx.projectID == "" || a.repo == nil {
		wfCtx.catalogPin = pin
		return nil
	}
	pinned, err := a.repo.PinProjectCatalog(ctx, db.CatalogPinScope{
		ProjectID: wfCtx.projectID, DaemonID: wfCtx.daemonID, UserID: wfCtx.userID,
		DraftRoot: workflowref.ProjectSlug(wfCtx.draftRoot),
	})
	if err != nil {
		return fmt.Errorf("pin the project's workflow catalog for this run: %w", err)
	}
	wfCtx.catalogPin = pinned
	return nil
}

// describeWorkflowSource is a root load's db.RunWorkflowSource: the catalog
// it pinned, whose machine and git state that is, and the definition the root
// ref resolved to.
func (a *LoadWorkflowActivity) describeWorkflowSource(ctx context.Context, input LoadWorkflowInput, wfCtx *workflowContext, loaded *loadedWorkflow) (db.RunWorkflowSource, error) {
	shadowed := loaded.Shadowed
	src := db.RunWorkflowSource{
		Kind: db.RunSourceNone,
		Root: db.RunRootDefinition{Ref: input.WorkflowName, Source: string(loaded.Source), ContentHash: loaded.ContentHash, Shadowed: &shadowed},
	}
	if loaded.ProjectDefinition != nil {
		src.Root.Path = loaded.ProjectDefinition.Path
	}
	// Who may decide the run's approvals is the root's to declare
	// (Workflow.approval): recorded here, read by the API when one is
	// decided (Reliant Engine §4.4).
	src.ApprovalDecider = loaded.Workflow.GetApproval().GetDecider()
	src.Root.ClosureDigest = a.closureDigest(ctx, input, wfCtx, loaded)
	if wfCtx.catalogPin == "" {
		return src, nil
	}
	src.CatalogPin = wfCtx.catalogPin
	catalog, found, err := a.repo.GetPinnedProjectCatalog(ctx, wfCtx.catalogPin)
	if err != nil {
		return src, err
	}
	if !found {
		return src, fmt.Errorf("catalog %s is no longer stored", wfCtx.catalogPin)
	}
	src.Kind = db.RunSourceUnion
	if p := catalog.Published; p != nil {
		src.Kind = db.RunSourcePublished
		src.Published = &db.RunPublishedVersion{
			OrgID: p.OrgID, Name: p.Name, Version: p.Version, VersionID: p.VersionID, BundleHash: p.BundleHash,
		}
		return src, nil
	}
	if catalog.DaemonID != "" {
		src.Kind, src.DaemonID, src.Repos = db.RunSourceMachine, catalog.DaemonID, catalog.RepoStates
	}
	return src, nil
}

// closureDigest is the digest of the root and every workflow it runs, or ""
// when it cannot be computed (closuredigest.Compute says why, and it is
// logged). Like the rest of the record it is best-effort: a run that needs a
// digest it does not have is refused where it is used.
func (a *LoadWorkflowActivity) closureDigest(ctx context.Context, input LoadWorkflowInput, wfCtx *workflowContext, loaded *loadedWorkflow) string {
	var store workflowsource.Store
	if a.repo != nil {
		store = a.repo
	}
	src := closuredigest.StoreSource(store, wfCtx.sourceOptions())
	digest, reason, err := closuredigest.Compute(ctx, loaded.Resolved, src)
	switch {
	case err != nil:
		logging.WarnContext(ctx, "could not compute the run's closure digest",
			"workflow_name", input.WorkflowName, "catalog_pin", wfCtx.catalogPin, "error", err)
	case digest == "":
		logging.InfoContext(ctx, "the run's workflow has no closure digest",
			"workflow_name", input.WorkflowName, "catalog_pin", wfCtx.catalogPin, "reason", reason)
	}
	return digest
}

// workflowContext holds the resolved context needed for workflow loading
type workflowContext struct {
	userID    string
	projectID string
	// draftRoot is the one workflow that may be loaded from an unfinished
	// draft: the root of a builder test run. Empty for every other chat.
	draftRoot string
	// daemonID is the machine the run executes on (the chat's pin). Its
	// workflows and presets are that machine's own synced catalog, the one
	// a trigger was admitted against, not the union of every machine's.
	daemonID string
	// projectFirst is an automation's precedence (launch.AutomationPrecedence):
	// a run its trigger started resolves the project's workflow before the
	// owner's own of the same name, as its activation was admitted.
	projectFirst bool
	// catalogPin is the project catalog the run started with
	// (workflowsource.Options.CatalogPin).
	catalogPin string
	// unreadable is the first child workflow or preset tree validation
	// could not read (a store error, not an absent one): Execute retries
	// such a load instead of reporting the tree invalid.
	unreadable error
	// endUserID and engineAppID are the chat's Engine attribution
	// (chats.end_user_id, chats.engine_app_id): what a root load reports for
	// the run's metering (LoadWorkflowOutput.EndUserID, EngineAppID).
	endUserID   string
	engineAppID string
	// mainThread is the chat's main thread.
	mainThread string
}

// recordUnreadable keeps err when it is a failure to read the catalog
// (workflowsource.StoreError), or the activity's context ended under it.
func (c *workflowContext) recordUnreadable(ctx context.Context, err error) {
	if c == nil || c.unreadable != nil || err == nil {
		return
	}
	var storeErr *workflowsource.StoreError
	if errors.As(err, &storeErr) || ctx.Err() != nil {
		c.unreadable = err
	}
}

// readFailure is why this load could not read what tree validation needed,
// as a retryable error, or nil when every read answered. A context that
// ended counts even when no loader saw it: a read it cut short may have
// been reported as an absence.
func (c *workflowContext) readFailure(ctx context.Context) error {
	switch {
	case c != nil && c.unreadable != nil:
		return &catalogUnreadableError{cause: c.unreadable}
	case ctx.Err() != nil:
		return &catalogUnreadableError{cause: context.Cause(ctx)}
	}
	return nil
}

// catalogUnreadableErrType is the Temporal error type of a workflow load
// that could not read a child workflow or preset its tree names.
const catalogUnreadableErrType = "WorkflowCatalogUnreadable"

// catalogUnreadableError is a workflow load whose tree validation could not
// READ a child workflow or preset (the store failed, or the worker shut down
// mid-read). It says nothing about whether the tree is valid, so it must
// retry, never fail the run as "preset not found". It is a selfSchedulingRetry
// of the runtime's (on the step's own backoff), which also keeps its text,
// whatever the store's error said, away from the terminal-pattern match.
type catalogUnreadableError struct{ cause error }

func (e *catalogUnreadableError) Error() string {
	return fmt.Sprintf("could not read the workflows and presets it uses (temporary, retrying): %v", e.cause)
}

func (e *catalogUnreadableError) Unwrap() error { return e.cause }

// RetryAfter retries on the step's own retry policy (a zero delay).
func (e *catalogUnreadableError) RetryAfter() (time.Duration, bool) { return 0, true }

func (e *catalogUnreadableError) TemporalErrorType() string { return catalogUnreadableErrType }

// sourceOptions is whose workflows, in which project, a ref resolves against.
func (c *workflowContext) sourceOptions() workflowsource.Options {
	if c == nil {
		return workflowsource.Options{}
	}
	return workflowsource.Options{UserID: c.userID, ProjectID: c.projectID, DaemonID: c.daemonID, ProjectFirst: c.projectFirst, DraftRoot: c.draftRoot, CatalogPin: c.catalogPin}
}

// resolveWorkflowContext resolves whose workflows, in which project and on
// which machine, a chat's refs resolve against. It resolves no directory: the
// run's working directory is the project's checkout on the machine that runs
// each call, resolved at dispatch.
func (a *LoadWorkflowActivity) resolveWorkflowContext(ctx context.Context, chatID string) (*workflowContext, error) {
	if chatID == "" {
		return nil, fmt.Errorf("chat ID is empty")
	}

	if a.repo == nil {
		return nil, fmt.Errorf("repository not available")
	}

	chat, err := chatviews.Of(a.repo).GetChat(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("failed to get chat: %w", err)
	}

	o := workflowsource.ChatOptions(chat)
	wfCtx := &workflowContext{
		userID: o.UserID, projectID: o.ProjectID, projectFirst: o.ProjectFirst, draftRoot: o.DraftRoot, daemonID: o.DaemonID,
	}
	if chat.EndUserID != nil {
		wfCtx.endUserID = *chat.EndUserID
	}
	wfCtx.mainThread = chat.MainThreadID()
	wfCtx.engineAppID = a.chatEngineApp(ctx, chatID)

	return wfCtx, nil
}

// chatEngineApp is the Engine app that started the chat (chats.engine_app_id),
// read from the chat's own row: the chats_with_activity view does not carry
// it. "" without a chat-row reader (WithChatRows) or when the chat has none.
// A read failure is logged and leaves the run unattributed to an app:
// attribution never fails a run.
func (a *LoadWorkflowActivity) chatEngineApp(ctx context.Context, chatID string) string {
	if a.chatRows == nil {
		return ""
	}
	row, err := a.chatRows.GetChatRow(ctx, chatID)
	if err != nil {
		logging.WarnContext(ctx, "could not read the chat's Engine app; the run's calls are not attributed to one",
			"chat_id", chatID, "error", err)
		return ""
	}
	if row == nil || row.EngineAppID == nil {
		return ""
	}
	return *row.EngineAppID
}

// loadWorkflowByName loads a workflow by name from either builtin FS or DB.
func (a *LoadWorkflowActivity) loadWorkflowByName(ctx context.Context, workflowName string, wfCtx *workflowContext) (*reliantv1.Workflow, error) {
	_, loaded, err := a.loadWorkflowByNameWithRaw(ctx, workflowName, wfCtx)
	if err != nil {
		return nil, err
	}
	return loaded.Workflow, nil
}

// loadWorkflowByNameWithRaw loads a workflow and returns both raw YAML and
// parsed proto. It resolves the name by the one rule every surface shares
// (workflowref, fed by workflowsource): builtin:// from the embedded
// builtins; project:// or a bare name from the user's own workflows, then the
// project's synced .reliant/workflows, by name:.
func (a *LoadWorkflowActivity) loadWorkflowByNameWithRaw(ctx context.Context, workflowName string, wfCtx *workflowContext) ([]byte, *loadedWorkflow, error) {
	var store workflowsource.Store
	if a.repo != nil {
		store = a.repo
	}
	resolved, err := workflowsource.Resolve(ctx, store, wfCtx.sourceOptions(), workflowName)
	if err != nil {
		return nil, nil, fmt.Errorf("workflow %q: %w", workflowName, err)
	}

	hasTemplates := bytes.Contains(resolved.YAML, []byte("{{"))
	contentHash := cfg.DefinitionHash(resolved.YAML)
	if resolved.Source == workflowref.SourceBuiltin {
		return resolved.YAML, &loadedWorkflow{Workflow: resolved.Workflow, HasTemplates: hasTemplates, Source: resolved.Source, ContentHash: contentHash, Shadowed: resolved.Shadowed, Resolved: resolved}, nil
	}

	// Re-marshal to YAML for template resolution
	yamlData, err := wfyaml.MarshalWorkflow(resolved.Workflow)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal workflow to YAML: %w", err)
	}
	loaded := &loadedWorkflow{Workflow: resolved.Workflow, HasTemplates: hasTemplates, Source: resolved.Source, ContentHash: contentHash, Shadowed: resolved.Shadowed, Resolved: resolved}
	if resolved.Source == workflowref.SourceProject {
		loaded.ProjectDefinition = &types.ProjectDefinition{
			Path: workflowref.ProjectRelative(resolved.Path), ContentHash: contentHash,
		}
	}
	return yamlData, loaded, nil
}

// loadBuiltinWorkflowWithRaw loads a builtin workflow and returns raw YAML + parsed proto.
func loadBuiltinWorkflowWithRaw(name string) ([]byte, *loadedWorkflow, error) {
	if !strings.HasPrefix(name, workflowref.BuiltinScheme) {
		name = workflowref.BuiltinScheme + name
	}
	return (&LoadWorkflowActivity{}).loadWorkflowByNameWithRaw(context.Background(), name, nil)
}

// createWorkflowLoader creates a validation.WorkflowLoader for tree validation.
func (a *LoadWorkflowActivity) createWorkflowLoader(ctx context.Context, wfCtx *workflowContext) validation.WorkflowLoader {
	return func(workflowName string) (*reliantv1.Workflow, error) {
		wf, err := a.loadWorkflowByName(ctx, workflowName, wfCtx)
		wfCtx.recordUnreadable(ctx, err)
		return wf, err
	}
}

// createPresetLoader creates a PresetLoader function for validation.
// Loads from the presets the run's machine synced (the union when it has
// never synced the project; see workflowsource.ProjectPresets), then falls
// back to builtins.
func (a *LoadWorkflowActivity) createPresetLoader(ctx context.Context, wfCtx *workflowContext) validation.PresetLoader {
	return func(presetName string) (map[string]interface{}, error) {
		// One column, not the whole config row (see GetProjectPresetsJSON).
		if wfCtx.projectID != "" && a.repo != nil {
			presets, err := projectPresets(ctx, a.repo, wfCtx.projectID, wfCtx.daemonID, wfCtx.catalogPin)
			// A preset the store could not read is not a missing one:
			// report the read, never "preset not found", and let Execute
			// retry the load. Any other error (a pin that is gone, a
			// catalog that does not parse) falls back to builtins as before.
			var storeErr *workflowsource.StoreError
			if err != nil && (errors.As(err, &storeErr) || ctx.Err() != nil) {
				err = fmt.Errorf("read preset %s of project %s: %w", presetName, wfCtx.projectID, err)
				wfCtx.recordUnreadable(ctx, err)
				return nil, err
			}
			if err == nil {
				if sp := cfg.FindStoredPresetByName(presets, presetName); sp != nil {
					p, err := preset.ParsePreset([]byte(sp.YAMLContent), presetName)
					if err != nil {
						// The run's machine's preset is broken: fail closed
						// rather than run a builtin of the same name.
						return nil, fmt.Errorf("preset %s (%s): %w", presetName, sp.RelativePath, err)
					}
					return p.Params, nil
				}
			}
		}

		// Fall back to builtin presets
		builtinPath := "presets/" + presetName + ".yaml"
		data, err := builtin.BuiltinPresetsFS.ReadFile(builtinPath)
		if err == nil {
			p, err := preset.ParsePreset(data, presetName)
			if err == nil {
				return p.Params, nil
			}
		}

		return nil, fmt.Errorf("preset not found: %s", presetName)
	}
}

// loadBuiltinWorkflow is a convenience wrapper for tests.
func loadBuiltinWorkflow(name string) (*reliantv1.Workflow, error) {
	_, loaded, err := loadBuiltinWorkflowWithRaw("builtin://" + name)
	if err != nil {
		return nil, err
	}
	return loaded.Workflow, nil
}

// projectPresets reads a run's project presets: from its pinned catalog when
// it has one, else its machine's (workflowsource.ProjectPresets).
func projectPresets(ctx context.Context, repo interface {
	GetProjectPresetsJSON(ctx context.Context, projectID string) (*string, error)
	workflowsource.PinnedStore
}, projectID, daemonID, pin string) ([]cfg.StoredPreset, error) {
	if pin != "" {
		return workflowsource.PinnedPresets(ctx, repo, pin)
	}
	return workflowsource.ProjectPresets(ctx, repo, projectID, daemonID)
}

// WithChatStarts sets where a root load reads how the chat of an end user's run
// was started (LoadWorkflowOutput.EndUserInputs).
func (a *LoadWorkflowActivity) WithChatStarts(starts ChatStartReader) *LoadWorkflowActivity {
	a.starts = starts
	return a
}

// maxForkDepth bounds the walk from a chat's thread to the one it began at.
const maxForkDepth = 64

// endUserInputs is where an end user's chat got the inputs its runs are built
// from: the app's start, or elsewhere. They are the app's only when the chat,
// and every chat it was branched from, can be followed back to one whose
// launch record is an app's start: a branch keeps its source's stored inputs.
// Where that cannot be told (no record, a source that was deleted) they count
// as from elsewhere. A chat with no end user has "", or FromElsewhere when its
// run was started from an end user's run. A read that fails fails the load.
func (a *LoadWorkflowActivity) endUserInputs(ctx context.Context, chatID string, wfCtx *workflowContext) (string, error) {
	if wfCtx.endUserID == "" {
		// The inputs of a run another run started are never the app's.
		limit, err := a.limits.read(ctx, a.launches, chatID)
		if err != nil || !limit.Limited {
			return "", err
		}
		return types.EndUserInputsFromElsewhere, nil
	}
	if a.starts == nil {
		return types.EndUserInputsFromElsewhere, nil
	}
	// recorded says, per chat already read, whether it has a launch record.
	recorded := map[string]bool{}
	threadID := wfCtx.mainThread
	for depth := 0; threadID != "" && depth < maxForkDepth; depth++ {
		thread, err := a.starts.GetThread(ctx, threadID)
		if svcerr.IsNotFound(err) {
			return types.EndUserInputsFromElsewhere, nil
		}
		if err != nil {
			return "", fmt.Errorf("read the thread the chat began at: %w", err)
		}
		if _, read := recorded[thread.ChatID]; !read {
			found, elsewhere, err := a.launchRecord(ctx, thread.ChatID)
			if err != nil || elsewhere {
				return types.EndUserInputsFromElsewhere, err
			}
			recorded[thread.ChatID] = found
		}
		if thread.ParentThreadID == nil {
			if recorded[thread.ChatID] {
				return types.EndUserInputsFromApp, nil
			}
			break
		}
		threadID = *thread.ParentThreadID
	}
	return types.EndUserInputsFromElsewhere, nil
}

// launchRecord reports whether chatID has a launch event, and whether it shows
// something other than an app started the chat. An app's start is a chat start,
// or an agent start that names no parent chat (a run's own start names one);
// every other kind, one this build does not know included, is something else.
// A branch nobody has written in has no event.
func (a *LoadWorkflowActivity) launchRecord(ctx context.Context, chatID string) (found, elsewhere bool, err error) {
	event, err := a.starts.GetTriggerEventByChatID(ctx, chatID)
	if errors.Is(err, core.ErrTriggerEventNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("read how the chat was started: %w", err)
	}
	parent, _ := event.Payload["parent_chat_id"].(string)
	app := parent == "" && (event.Kind == core.TriggerEventKindChatStart || event.Kind == core.TriggerEventKindAgentStartRun)
	return true, !app, nil
}
