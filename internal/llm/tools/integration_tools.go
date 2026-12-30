// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/invopop/jsonschema"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/actingidentity"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

// TagIntegration marks every tool that comes from an integration manifest, so
// a workflow can grant them as a group (`tag:integration`).
const TagIntegration ToolTag = "integration"

// needsConnection reports whether an integration's calls require a
// credential: it declares auth and does not make it optional, or it
// authenticates through another integration's grant (`use`, e.g. google_docs
// through google's), having no auth of its own.
func needsConnection(m *reliantv1.IntegrationManifest) bool {
	conn := m.GetConnection()
	return (len(conn.GetAuth()) > 0 && !conn.GetAuthOptional()) || conn.GetUse() != nil
}

var (
	gatedToolsOnce sync.Once
	gatedTools     map[string]*reliantv1.IntegrationManifest
)

// connectionGated maps every integration tool whose integration needs a
// connection to that integration's manifest.
func connectionGated() map[string]*reliantv1.IntegrationManifest {
	gatedToolsOnce.Do(func() {
		gatedTools = map[string]*reliantv1.IntegrationManifest{}
		cat, err := catalog.Builtin()
		if err != nil {
			return
		}
		for _, m := range cat.Manifests() {
			if !needsConnection(m) {
				continue
			}
			for _, a := range m.GetActions() {
				if a.GetTool().GetExpose() {
					gatedTools[manifest.ToolName(m, a)] = m
				}
			}
		}
	})
	return gatedTools
}

// ConnectionGatedIntegration reports the integration a tool authenticates
// through when that integration needs a connection, so the tool may be offered
// only to a run whose owner has one (UsableIntegrations). Every other tool,
// including an integration's that needs no credential (http__request), is not
// gated.
//
// The registry holds every exposed action regardless: availability is a
// property of the run's owner, not of the process, so it is decided per
// request by call_llm rather than baked into a registry built owner-blind
// (INTEGRATIONS.md §3.2: a tool that is present-and-401ing is worse than
// absent).
func ConnectionGatedIntegration(name string) (integrationID string, gated bool) {
	m, ok := connectionGated()[name]
	if !ok {
		return "", false
	}
	return m.GetId(), true
}

var (
	mutatingToolsOnce sync.Once
	mutatingTools     map[string]bool
)

// MutatingIntegrationAction reports whether name is an integration tool whose
// manifest action changes external state (`mutates: true`): it posts, sends,
// creates or updates something outside Reliant. Read from the manifest, so a
// new integration classifies itself.
func MutatingIntegrationAction(name string) bool {
	mutatingToolsOnce.Do(func() {
		mutatingTools = map[string]bool{}
		cat, err := catalog.Builtin()
		if err != nil {
			// No catalog means no integration tools in the registry either
			// (integrationToolDefinitions), so there is nothing to classify.
			return
		}
		for _, m := range cat.Manifests() {
			for _, a := range m.GetActions() {
				if a.GetTool().GetExpose() && a.GetMutates() {
					mutatingTools[manifest.ToolName(m, a)] = true
				}
			}
		}
	})
	return mutatingTools[name]
}

// connectionAvailability is the half of a credential source that can say,
// without resolving a credential for any call, which integrations a run's
// owner could authenticate now. Declared here, where it is consumed:
// connauth.Service implements it by walking the same resolution order its
// Credential uses (the owner's default saved connection, else a delegated
// authority), so a tool offered because of it is a tool whose call will find
// a credential.
type connectionAvailability interface {
	UsableIntegrations(ctx context.Context, runID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]bool, error)
}

// UsableIntegrations reports which of the named integrations the run's owner
// can authenticate now, asked of the credential source this factory's
// integration tools execute through. The run is identified exactly as an
// integration tool identifies it at call time (integrationRunID), so the
// answer is about the owner the call will act as.
//
// It fails closed: a factory with no credential source, or one that cannot
// answer, reports nothing usable; so does an integration that needs no
// connection (it is never gated). An error is returned for the caller to log,
// alongside whatever the source did establish.
func (f *ToolsFactory) UsableIntegrations(ctx context.Context, chatID, thread string, integrationIDs []string) (map[string]bool, error) {
	return askAccess(f, integrationIDs, func(c connectionAvailability, specs map[string]*reliantv1.ConnectionSpec) (map[string]bool, error) {
		return c.UsableIntegrations(ctx, integrationRunID(chatID, thread), specs)
	})
}

// accessReporter is connectionAvailability with the reason an integration is
// not usable, also asked before a run exists. connauth.Service implements it.
type accessReporter interface {
	IntegrationAccess(ctx context.Context, runID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]httpaction.Access, error)
	IntegrationAccessBy(ctx context.Context, userID, orgID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]httpaction.Access, error)
}

// IntegrationAccess is UsableIntegrations with the reason an integration is not
// usable. One that is missing from the answer could not be judged.
func (f *ToolsFactory) IntegrationAccess(ctx context.Context, chatID, thread string, integrationIDs []string) (map[string]httpaction.Access, error) {
	return askAccess(f, integrationIDs, func(c accessReporter, specs map[string]*reliantv1.ConnectionSpec) (map[string]httpaction.Access, error) {
		return c.IntegrationAccess(ctx, integrationRunID(chatID, thread), specs)
	})
}

// IntegrationAccessBy is IntegrationAccess for a chat userID has yet to start
// in orgID ("" for none), which the caller has verified they may.
func (f *ToolsFactory) IntegrationAccessBy(ctx context.Context, userID, orgID string, integrationIDs []string) (map[string]httpaction.Access, error) {
	return askAccess(f, integrationIDs, func(c accessReporter, specs map[string]*reliantv1.ConnectionSpec) (map[string]httpaction.Access, error) {
		return c.IntegrationAccessBy(ctx, userID, orgID, specs)
	})
}

// askAccess asks f's credential source, when it is a C, about the integrations
// that need a connection. The answer holds none but those.
func askAccess[C any, V bool | httpaction.Access](f *ToolsFactory, integrationIDs []string, ask func(C, map[string]*reliantv1.ConnectionSpec) (map[string]V, error)) (map[string]V, error) {
	out := map[string]V{}
	source, ok := f.integrationCredentials().(C)
	if !ok || len(integrationIDs) == 0 {
		return out, nil
	}
	cat, err := catalog.Builtin()
	if err != nil {
		return out, err
	}
	specs := make(map[string]*reliantv1.ConnectionSpec, len(integrationIDs))
	for _, m := range cat.Manifests() {
		for _, id := range integrationIDs {
			if m.GetId() == id && needsConnection(m) {
				specs[id] = m.GetConnection()
			}
		}
	}
	if len(specs) == 0 {
		return out, nil
	}
	answer, err := ask(source, specs)
	var none V
	for id := range specs {
		if v := answer[id]; v != none {
			out[id] = v
		}
	}
	return out, err
}

// namedConnectionAvailability is the half of a credential source that can
// say whether a run could authenticate with the connections an agent node
// NAMES (a call_llm node's `connections`), without falling back to anything else.
// connauth.Service implements it.
type namedConnectionAvailability interface {
	UsableConnections(ctx context.Context, runID string, named map[string]string) (map[string]bool, error)
}

// UsableNamedConnections reports which of the integrations a node names a
// connection for (integration id to connection id) the run can authenticate
// with that connection now. An integration the node names is decided by this
// answer alone: it is never offered on the owner's default connection or a
// delegated authority's credential, because its tools are bound to the named
// connection and a call would use nothing else.
//
// It fails closed, as UsableIntegrations does: no credential source, or one
// that cannot answer, makes nothing usable.
func (f *ToolsFactory) UsableNamedConnections(ctx context.Context, chatID, thread string, named map[string]string) (map[string]bool, error) {
	usable := map[string]bool{}
	checker, ok := f.integrationCredentials().(namedConnectionAvailability)
	if !ok || len(named) == 0 {
		return usable, nil
	}
	answer, err := checker.UsableConnections(ctx, integrationRunID(chatID, thread), named)
	for id := range named {
		if answer[id] {
			usable[id] = true
		}
	}
	return usable, err
}

// integrationRunID is the run an integration tool executes in: the workflow
// the tool runs under (its thread), falling back to the chat for runs whose
// id is the chat id. Shared by the call and by the availability check, so the
// two always ask about the same owner.
func integrationRunID(chatID, thread string) string {
	if thread != "" {
		return thread
	}
	return chatID
}

var (
	integrationRunnerOnce sync.Once
	integrationRunner     *httpaction.Runner
)

// UseIntegrationRunner swaps the runner integration tools execute through and
// returns a restore func. For tests that must trust an httptest TLS server.
func UseIntegrationRunner(r *httpaction.Runner) (restore func()) {
	integrationRunnerOnce.Do(func() {})
	prev := integrationRunner
	integrationRunner = r
	return func() { integrationRunner = prev }
}

func sharedIntegrationRunner() *httpaction.Runner {
	integrationRunnerOnce.Do(func() { integrationRunner = httpaction.NewRunner(netguard.New()) })
	return integrationRunner
}

var (
	deprecatedIntegrationsOnce sync.Once
	deprecatedIntegrations     map[string]string
)

// deprecatedIntegrationTools maps every exposed integration tool whose
// manifest deprecates it (tool.deprecated) to that text. See DeprecatedTool.
func deprecatedIntegrationTools() map[string]string {
	deprecatedIntegrationsOnce.Do(func() {
		deprecatedIntegrations = map[string]string{}
		cat, err := catalog.Builtin()
		if err != nil {
			return
		}
		for _, m := range cat.Manifests() {
			for _, a := range m.GetActions() {
				if text := a.GetTool().GetDeprecated(); a.GetTool().GetExpose() && text != "" {
					deprecatedIntegrations[manifest.ToolName(m, a)] = text
				}
			}
		}
	})
	return deprecatedIntegrations
}

// integrationToolDefinitions turns every exposed manifest action into a
// registry entry. Placement comes from the manifest, which only curated
// manifests may set to server or any. Whether a run may be OFFERED one whose
// integration needs a connection is decided per run's owner
// (ConnectionGatedIntegration), not here.
func integrationToolDefinitions() []ToolDefinition {
	cat, err := catalog.Builtin()
	if err != nil {
		return nil
	}
	var defs []ToolDefinition
	for _, m := range cat.Manifests() {
		for _, a := range m.GetActions() {
			if !a.GetTool().GetExpose() {
				continue
			}
			defs = append(defs, ToolDefinition{
				Name: manifest.ToolName(m, a),
				Factory: func(f *ToolsFactory) Tool {
					return newIntegrationTool(m, a, f.integrationCredentials(), f.integrationLedger(), f.integrationAttachments())
				},
				Tags:      []ToolTag{TagIntegration},
				Placement: Placement(a.GetPlacement()),
			})
		}
	}
	return defs
}

type integrationTool struct {
	manifest *reliantv1.IntegrationManifest
	action   *reliantv1.ActionSpec
	bindings Bindings
	// hidden are parameters left out of the model-facing schema besides the
	// bound ones (HideEndUserParams).
	hidden []string
	// credentials resolves the `connection` param for the run's owner. The
	// owner is read from the run record by the source, never taken from the
	// model's arguments.
	credentials httpaction.CredentialSource
	// ledger records a mutating call before it is made (nil records nothing).
	ledger writeledger.Service
	// attachments is the store the call's chat attachments are read from and
	// saved to (CallSite.Attachments, bound per call to the chat's owner);
	// nil leaves every call without attachments.
	attachments chatattach.Store
}

var _ BindableTool = (*integrationTool)(nil)

// WithBindings returns a copy with parameters bound. A bound parameter leaves
// the model's schema and is merged back in at call time, which is how a
// workflow pins, say, a request's URL so the agent cannot redirect it.
func (t *integrationTool) WithBindings(bindings Bindings) (Tool, error) {
	merged := t.bindings.Merge(bindings)
	for _, name := range merged.Names() {
		props := t.fullSchema().Properties
		if props == nil {
			return t, fmt.Errorf("%s: %w: %q", t.Name(), ErrUnknownBoundParam, name)
		}
		if _, ok := props.Get(name); !ok {
			return t, fmt.Errorf("%s: %w: %q", t.Name(), ErrUnknownBoundParam, name)
		}
	}
	clone := *t
	clone.bindings = merged
	return &clone, nil
}

func (t *integrationTool) Bindings() Bindings { return t.bindings }

func newIntegrationTool(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, credentials httpaction.CredentialSource, ledger writeledger.Service, attachments chatattach.Store) Tool {
	return &integrationTool{manifest: m, action: a, credentials: credentials, ledger: ledger, attachments: attachments}
}

// integrationAttachments is the store integration tools move chat
// attachments through, or nil without a database (no attachments, rather
// than a nil *orm.Client that would pass for a store).
func (f *ToolsFactory) integrationAttachments() chatattach.Store {
	if f == nil || f.opts == nil || f.opts.Repo == nil {
		return nil
	}
	return ChatsPublishing(f.opts.Repo, f.opts.Publisher)
}

func (f *ToolsFactory) integrationLedger() writeledger.Service {
	if f == nil || f.opts == nil {
		return nil
	}
	return f.opts.WriteLedger
}

func (f *ToolsFactory) integrationCredentials() httpaction.CredentialSource {
	if f == nil || f.opts == nil {
		return nil
	}
	return f.opts.IntegrationCredentials
}

// fullSchema builds a fresh schema on every call: withoutBoundParams mutates
// what it is given, so a cached one would leak one workflow's bindings into
// every other user of the shared tool.
func (t *integrationTool) fullSchema() *jsonschema.Schema {
	if t.action.GetParams() != nil {
		if raw, err := json.Marshal(t.action.GetParams().AsMap()); err == nil {
			var s jsonschema.Schema
			if json.Unmarshal(raw, &s) == nil {
				return &s
			}
		}
	}
	return &jsonschema.Schema{Type: "object"}
}

func (t *integrationTool) Name() string { return manifest.ToolName(t.manifest, t.action) }

func (t *integrationTool) Description() string {
	if d := t.action.GetDescription(); d != "" {
		return d
	}
	return t.action.GetDisplayName()
}

func (t *integrationTool) ParamSchema() *jsonschema.Schema {
	schema := withoutBoundParams(t.fullSchema(), t.bindings)
	if schema.Properties != nil {
		for _, param := range t.hidden {
			schema.Properties.Delete(param)
		}
	}
	return schema
}

// RequiresPermission asks for approval exactly when the manifest says the
// action changes external state, unless the confirm policy applies: its
// approval card is that action's permission prompt, so the user is not asked
// twice (integration_confirm.go). A call that sets one of the tool's
// file_write_params writes to the user's disk, so it is asked too, whatever
// the action does elsewhere (save_attachment's rule).
func (t *integrationTool) RequiresPermission(_ *rctx.ToolContext, call ToolCall) (bool, error) {
	if t.action.GetMutates() && !confirmsEveryCall(t.action) {
		return true, nil
	}
	return t.writesFile(call.Input), nil
}

// writesFile reports whether input sets one of the tool's file_write_params
// to a non-blank string, after the same repair Run applies (including aliases).
// If repair fails, ask for approval rather than assume the call cannot write.
func (t *integrationTool) writesFile(input string) bool {
	names := t.action.GetTool().GetFileWriteParams()
	if len(names) == 0 || strings.TrimSpace(input) == "" {
		return false
	}
	input, err := t.repairModelInput(input)
	if err != nil {
		return true
	}
	var params map[string]any
	if json.Unmarshal([]byte(input), &params) != nil {
		return true
	}
	for _, n := range names {
		if s, ok := params[n].(string); ok && strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

// repairModelInput gives integration tools the same input repair every
// wrapped tool gets (ToolWrapper.Run): a number or boolean sent as a quoted
// string ({"pull_number": "109"}), or an array/object sent as a JSON-encoded
// string, is coerced to the type the schema declares before validation.
// Without it the runner's own validator rejected the call as `type: 109 has
// type "string", want "integer"` — a message in which the quotes that are
// the problem do not appear, so the model repeated the same call.
//
// It validates against the model-facing schema, before bound values are
// merged, exactly as ToolWrapper does; the runner still validates the merged
// params against the full manifest schema afterwards.
func (t *integrationTool) repairModelInput(input string) (string, error) {
	if strings.TrimSpace(input) == "" {
		return input, nil
	}
	schema := t.ParamSchema()
	if schema == nil {
		return input, nil
	}
	repaired, err := validateJSONSchemaWithRepair(t.Name(), normalizeModelInput(input, schema), schema)
	if err != nil {
		return "", fmt.Errorf("JSON Schema validation failed: %w", err)
	}
	return repaired, nil
}

func (t *integrationTool) Run(rc *rctx.ToolContext, call ToolCall) (ToolResponse, error) {
	resolved, err := resolveBindings(t.bindings, nil, rc)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	input, err := checkBoundKeys(t.Name(), call.Input, resolved)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	// The parameters as the call named them, before repair may rename one.
	asked := normalizeModelInput(input, t.ParamSchema())
	if input, err = t.repairModelInput(input); err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	if err := checkConstraints(t.Name(), input, t.bindings); err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	if input, err = applyBindingsToInput(input, resolved); err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	var params map[string]any
	if input != "" {
		if err := json.Unmarshal([]byte(input), &params); err != nil {
			return NewTextErrorResponse(fmt.Sprintf("invalid parameters: %v", err)), nil
		}
	}
	ctx := rc.Context
	if ctx == nil {
		return NewTextErrorResponse("no execution context"), nil
	}
	// MCP defaults must be explicit on the approval card as well as on the
	// wire. Do not replace a caller's explicit notification choice.
	for key, value := range t.manifest.GetMcp().GetTools()[t.action.GetMcpTool()].GetParamDefaults().GetFields() {
		if params == nil {
			params = map[string]any{}
		}
		if _, set := params[key]; !set {
			params[key] = value.AsInterface()
		}
	}
	params = stampOwningChat(t.manifest.GetId(), t.action.GetId(), params, rc.ChatID)
	// An end user's run is held to its rule here, on the final parameters:
	// after repair, bindings and defaults, before any card or send.
	if refusal := endUserSendRefusal(ctx, t.Name(), t.fullSchema(), asked, params); refusal != "" {
		return NewTextErrorResponse(refusal), nil
	}
	// The confirm policy runs before the ledger: a call that pauses or is
	// declined was never made, so there is nothing to record.
	ctx, stop := t.confirmGate(ctx, call.ID, params)
	if stop != nil {
		return *stop, nil
	}
	who := actingidentity.From(ctx)
	site := httpaction.CallSite{
		RunID: integrationRunID(rc.ChatID, rc.Thread), ToolCallID: call.ID,
		ActingIdentity: who.Kind, Automation: who.Automation,
		// The chat's owner's attachments, never the request identity's:
		// ForChat reads the owner from the chat at call time.
		Attachments: chatattach.ForChat(t.attachments, rc.ChatID),
		// The chat's machine, for a param that names a file by path.
		Files: integrationFiles(rc),
	}
	var runner writeledger.Runner = sharedIntegrationRunner()
	if t.ledger != nil {
		runner = t.ledger.Wrap(runner)
	}
	result, err := runner.RunAuthenticated(ctx, t.manifest, t.action, params, t.credentials, site)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	resp := NewTextResponse(result.Content)
	resp.IsError = result.IsError
	if result.Data != nil || result.ConnectionID != "" || result.InputRequired != nil {
		meta := map[string]any{}
		for k, v := range result.Data {
			meta[k] = v
		}
		if result.ConnectionID != "" {
			meta["connection_id"] = result.ConnectionID
		}
		// A vendor's pause (Google's input_required) travels to the workflow
		// in the metadata, which replays the call with the person's answer.
		// Its request_state is the vendor's: never log this metadata unredacted
		// (RedactInputRequired).
		for k, v := range toolinput.Encode(t.vendorInputRequired(result.InputRequired)) {
			meta[k] = v
		}
		resp = WithResponseMetadata(resp, meta)
	}
	return resp, nil
}

// vendorInputRequired completes the executor's pause with the tool it paused,
// so the workflow can name it on the card and replay it. It returns nil for
// nil.
func (t *integrationTool) vendorInputRequired(ir *toolinput.InputRequired) *toolinput.InputRequired {
	if ir == nil {
		return nil
	}
	out := *ir
	if out.Source == "" {
		out.Source = toolinput.SourceVendor
	}
	if out.Integration == "" {
		out.Integration = t.manifest.GetId()
	}
	if out.Tool == "" {
		out.Tool = t.Name()
	}
	return &out
}
