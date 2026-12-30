package trigger

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/integrations/ghdelegated"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/preset"
	"github.com/reliant-labs/reliant/internal/triggers"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	runtime "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

const maxApprovalDependencies = 64
const maxApprovalSnapshotBytes = 2 * 1024 * 1024

// analyzeClosure is the validation an approval snapshot runs; a test counts
// its passes.
var analyzeClosure = validation.StaticAnalysisWithOptions

// A snapshot is request-local, never stored in approval.title/audit. Validation's
// loader walks ALL referenced children (including spawn and inline/failure
// branches); memoization terminates self-spawn cycles. Limits fail closed.
type activationSnapshot struct {
	Workflows       map[string]string
	Presets         map[string]*preset.Preset
	EffectiveInputs map[string]any
	ToolBindings    any
	Connection      any
	// Summary contains only structural counts and tool declaration categories,
	// never a prompt, expression, input value, command or graph literal.
	Summary []string
	// Capabilities are the powers the closure uses (activation_capabilities.go):
	// what the approval policy compares before and after a change. The row's
	// own identity and machine are added by the caller.
	Capabilities automationpolicy.Capabilities
	// EntitlementOrgs is the sorted org set the card judged feature-gated
	// tools in (entitlementOrgs), set only when the closure reaches a gated
	// tool. It is in the hash, so an approval given under one org set does
	// not carry over to another; omitted otherwise, so a card that reaches
	// no gated tool hashes exactly as it did before gating existed.
	EntitlementOrgs []string `json:",omitempty"`
	bytes           int
}

// orgsOf is the activation's org set (activationOrgs): the card names a
// feature-gated tool only to an owner entitled to it in every one of them
// (gatedToolHidden). It is resolved, and recorded in the snapshot, only when
// the closure reaches a gated tool.
func (s *Service) activationSnapshot(ctx context.Context, user string, def *pb.TriggerDefinition, wf *pb.Workflow, orgsOf func() ([]string, error)) (*activationSnapshot, error) {
	snap := &activationSnapshot{Workflows: map[string]string{}, Presets: map[string]*preset.Preset{}, Capabilities: automationpolicy.Capabilities{}}
	hidden := s.gatedToolHidden(ctx, user, func() []string {
		snap.EntitlementOrgs = entitlementOrgs(orgsOf)
		return snap.EntitlementOrgs
	})
	bindings, err := s.deps.Repo.ListSettingsByKey(ctx, user, "tool.bindings.%")
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	snap.ToolBindings = bindings
	// An org GitHub App installation is no saved connection: bindOrgGitHubApp
	// checked it is the org's, and the definition (in the approval hash)
	// names it.
	if def.GetConnectionId() != "" && !ghdelegated.IsOrgAppConnectionID(def.GetConnectionId()) {
		c, err := s.deps.Repo.GetConnection(ctx, user, def.GetConnectionId())
		if err != nil {
			return nil, svcerr.Wrap(err)
		}
		snap.Connection = c
		snap.Capabilities.Add(connectionCapabilities(c)...)
	}
	// Raw values only enter the memory-only digest, never its safe summary.
	loaded := map[string]*pb.Workflow{}
	// A pool's runs resolve on its agreed catalog (workflowMachine).
	machine := s.workflowMachine(ctx, user, def)
	var limitErr error
	account := func(data []byte) error {
		snap.bytes += len(data)
		if snap.bytes > maxApprovalSnapshotBytes || len(snap.Workflows)+len(snap.Presets) > maxApprovalDependencies {
			return refusedPrecondition("Activation approval dependency/size limit exceeded")
		}
		return nil
	}
	loadPreset := func(name string) (*preset.Preset, error) {
		if p, ok := snap.Presets[name]; ok {
			return p, nil
		}
		p, err := launch.ResolveRunPreset(ctx, s.deps.Repo, user, def.ProjectId, name)
		if err != nil {
			// Name what did not resolve (a preset name, never its values), so
			// the caller can fix it instead of guessing which dependency.
			return nil, refusedPrecondition(fmt.Sprintf("Could not resolve preset %q for approval", name))
		}
		snap.Presets[name] = p
		raw, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		if err = account(raw); err != nil {
			limitErr = err
			return nil, err
		}
		return p, nil
	}
	load := func(ref string) (*pb.Workflow, error) {
		key := workflowref.RefKey(ref)
		if w := loaded[key]; w != nil {
			return w, nil
		} // cycle detection: fingerprint once, no recursive expansion
		w, err := launch.ResolveRunWorkflowOn(ctx, s.deps.Repo, launch.AutomationScope(user, def.ProjectId, machine), ref)
		if err != nil {
			// Resolved on the activation's own machine (or its pool's agreed
			// catalog), not the caller's checkout. The ref is named; it is a
			// name, not a value.
			return nil, refusedPrecondition(fmt.Sprintf("Could not resolve referenced workflow %q on the activation's machine for approval", ref))
		}
		loaded[key] = w
		snap.Workflows[key] = canonicalProto(w)
		if err = account([]byte(snap.Workflows[key])); err != nil {
			limitErr = err
			return nil, err
		}
		return w, nil
	}
	key := workflowref.RefKey(def.Workflow)
	loaded[key] = wf
	snap.Workflows[key] = canonicalProto(wf)
	if err := account([]byte(snap.Workflows[key])); err != nil {
		return nil, err
	}
	// Use the same full-tree validator/runtime loaders, but capture everything
	// they read rather than pretending the returned root is the executable tree.
	//
	// A pass validates its root and every definition it loads, and what it
	// finds depends on the definitions alone, never on the inputs a context
	// walks them with. So each definition is validated once per snapshot:
	// validated holds every key a clean pass covered. Re-validating per
	// context took pr-review-priority (three repos over an 8,000-line
	// pr-review) past the preview's 30s timeout, every attempt (2026-11-20).
	validated := map[string]bool{}
	analyze := func(w *pb.Workflow, ref string) *validation.Result {
		covered := []string{workflowref.RefKey(ref)}
		result := analyzeClosure(w, &validation.ValidationOptions{CanonicalWorkflowRef: ref, WorkflowLoader: func(ref string) (*pb.Workflow, error) {
			covered = append(covered, workflowref.RefKey(ref))
			return load(ref)
		}, PresetLoader: func(name string) (map[string]interface{}, error) {
			p, err := loadPreset(name)
			if err != nil {
				return nil, err
			}
			return p.Params, nil
		}})
		if limitErr == nil && !result.HasErrors() {
			for _, k := range covered {
				validated[k] = true
			}
		}
		return result
	}
	result := analyze(wf, def.Workflow)
	if limitErr != nil {
		return nil, limitErr
	}
	if result.HasErrors() {
		return nil, refusedPrecondition("Workflow dependency validation failed during approval")
	}
	inputs := map[string]any{}
	groups := make([]string, 0, len(def.Presets))
	for group := range def.Presets {
		groups = append(groups, group)
	}
	sort.Strings(groups)
	for _, group := range groups {
		p, err := loadPreset(def.Presets[group])
		if err != nil {
			return nil, err
		}
		inputs = preset.ApplyToInputs(p, inputs, group)
	}
	for k, v := range def.Params {
		inputs[k] = v.AsInterface()
	}
	snap.EffectiveInputs = runtime.ApplyDefaults(inputs, wf.GetInputs())
	// Inputs the declared trigger fills from each event are resolved once per
	// value the trigger's match allows (activation_event_inputs.go).
	rootContexts, eventLines, err := eventInputContexts(triggers.FindDeclaredTrigger(wf, def.GetWorkflowTrigger()), wf, snap.EffectiveInputs)
	if err != nil {
		return nil, err
	}
	snap.Summary = append(snap.Summary, eventLines...)
	// Explicitly traverse every captured definition to collect preset INPUT
	// defaults and spawn preset declarations too: the validator only loads
	// presets needed to validate child argument contracts, not every choice.
	contexts := map[string][]map[string]any{key: rootContexts}
	contextSeen := map[string]bool{}
	addContext := func(ref string, params map[string]any) error {
		w, err := load(ref)
		if err != nil {
			return err
		}
		effective := runtime.ApplyDefaults(params, w.GetInputs())
		raw, err := json.Marshal(effective)
		if err != nil {
			return err
		}
		ctxKey := workflowref.RefKey(ref) + string(raw)
		if contextSeen[ctxKey] {
			return nil
		}
		contextSeen[ctxKey] = true
		if len(contextSeen) > maxApprovalDependencies {
			return refusedPrecondition("Activation effective privilege context limit exceeded")
		}
		if err := account(raw); err != nil {
			return err
		}
		contexts[workflowref.RefKey(ref)] = append(contexts[workflowref.RefKey(ref)], effective)
		return nil
	}
	visited := map[string]int{}
	for {
		progress := false
		keys := make([]string, 0, len(loaded))
		for k := range loaded {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if visited[k] >= len(contexts[k]) {
				continue
			}
			// A preview past its deadline is answered already; stop spending
			// the worker's CPU on it.
			if err := ctx.Err(); err != nil {
				return nil, svcerr.Wrap(err)
			}
			progress = true
			valuesForContext := contexts[k][visited[k]]
			visited[k]++
			w := loaded[k]
			if !validated[k] {
				checked := analyze(w, k)
				if limitErr != nil {
					return nil, limitErr
				}
				if checked.HasErrors() {
					return nil, refusedPrecondition("Referenced workflow dependency validation failed during approval")
				}
			}
			var walk func(*pb.Workflow, map[string]any, int) error
			walk = func(w *pb.Workflow, values map[string]any, depth int) error {
				if depth > 32 {
					return refusedPrecondition("Activation inline workflow depth limit exceeded")
				}
				// Capture preset-input defaults (including groups) as effective choices.
				var walkInputs func(map[string]*pb.Input, map[string]any) error
				walkInputs = func(schema map[string]*pb.Input, values map[string]any) error {
					for name, input := range schema {
						if input.GetType() == "preset" {
							choices := []string{}
							switch value := values[name].(type) {
							case string:
								choices = append(choices, value)
							case []any:
								for _, v := range value {
									if s, ok := v.(string); ok {
										choices = append(choices, s)
									}
								}
							case []string:
								choices = value
							}
							for _, value := range choices {
								if value != "" {
									if strings.Contains(value, "{{") || strings.Contains(value, eventSupplied) {
										return refusedPrecondition("Preset dependencies must resolve before activation approval")
									}
									if _, err := loadPreset(value); err != nil {
										return err
									}
								}
							}
						}
						if input.GetType() == "group" {
							nested, _ := values[name].(map[string]any)
							if err := walkInputs(input.GetGroupInput().GetInputs(), nested); err != nil {
								return err
							}
						}
					}
					return nil
				}
				tainted := taintedInputs(values)
				if err := walkInputs(w.GetInputs(), values); err != nil {
					return err
				}
				if w.GetOnFailure() != nil {
					if err := walk(w.GetOnFailure(), values, depth+1); err != nil {
						return err
					}
				}
				if w.GetFinally() != nil {
					if err := walk(w.GetFinally(), values, depth+1); err != nil {
						return err
					}
				}
				secretSummary, secretCaps := secretDeclarationDisclosure(w, values, k, tainted)
				snap.Summary = append(snap.Summary, secretSummary...)
				snap.Capabilities.Add(secretCaps...)
				if model.DeclaresPermission(w, model.PermissionApprovalsDecide) {
					snap.Summary = append(snap.Summary, "Permission approvals:decide: the workflow declares that its steps may approve or deny requests")
					snap.Capabilities.Add(approvalsDecideCapability)
				}
				counts := map[string]int{}
				for _, node := range w.GetNodes() {
					counts[model.NodeType(node)]++
				}
				// Only known node kinds, never arbitrary authored node IDs.
				for _, kind := range []string{"run", "action", "call_llm", "invoke_tool", "workflow", "loop", "approval"} {
					if counts[kind] > 0 {
						snap.Summary = append(snap.Summary, fmt.Sprintf("Executable node kind %s: %d", kind, counts[kind]))
					}
				}
				for _, node := range w.GetNodes() {
					snap.Summary = append(snap.Summary, nodePrivilegeDisclosure(node, values, k, tainted)...)
					snap.Capabilities.Add(nodeCapabilities(node, values, k, tainted)...)
					if router := node.GetRouter(); router != nil {
						for _, candidate := range router.GetWorkflows() {
							if len(candidate.GetPresets()) == 0 {
								return refusedPrecondition("Router workflow candidates must enumerate preset choices for activation approval")
							}
							for _, name := range candidate.GetPresets() {
								p, err := loadPreset(name)
								if err != nil {
									return err
								}
								if err := addContext(candidate.GetRef(), preset.ApplyToInputs(p, map[string]any{}, "default")); err != nil {
									return err
								}
							}
						}
					}
					// Capture CEL-selected child preset names with the runtime resolver.
					// If event/runtime output decides a dependency we cannot approve a
					// complete closure now; fail closed rather than skip that dependency.
					var childRef string
					var childPresets map[string]string
					if a := node.GetWorkflow(); a != nil && a.GetInline() == nil {
						var args map[string]*structpb.Value
						var err error
						childRef, childPresets, args, err = resolveChildSelection("Workflow", node.GetId(), a.GetRef(), a.GetPresets(), a.GetArgs(), values, k, tainted)
						if err != nil {
							return err
						}
						snap.Summary = append(snap.Summary, childDirectoryDisclosure(a.GetProject(), tainted)...)
						params := map[string]any{}
						groups := make([]string, 0, len(childPresets))
						for group := range childPresets {
							groups = append(groups, group)
						}
						sort.Strings(groups)
						for _, group := range groups {
							name := childPresets[group]
							p, err := loadPreset(name)
							if err != nil {
								return err
							}
							params = preset.ApplyToInputs(p, params, group)
						}
						for _, name := range a.GetPassthrough() {
							if v, ok := values[name]; ok {
								params[name] = v
							}
						}
						for name, v := range args {
							params[name] = v.AsInterface()
						}
						if childRef != "" {
							if err := addContext(childRef, params); err != nil {
								return err
							}
						}
					}
					if childRef != "" {
						if _, err := load(childRef); err != nil {
							return err
						}
					}
					for _, name := range childPresets {
						if name != "" {
							if _, err := loadPreset(name); err != nil {
								return err
							}
						}
					}
					if a := node.GetWorkflow(); a != nil && a.GetInline() != nil {
						bodyValues, err := inlineBodyValues("Workflow", node.GetId(), a.GetInline(), a.GetArgs(), values, k, tainted)
						if err != nil {
							return err
						}
						if err := walk(a.GetInline(), bodyValues, depth+1); err != nil {
							return err
						}
					}
					if a := node.GetLoop(); a != nil && a.GetInline() == nil {
						ref, loopPresets, args, err := resolveChildSelection("Loop", node.GetId(), a.GetRef(), a.GetPresets(), a.GetArgs(), values, k, tainted)
						if err != nil {
							return err
						}
						snap.Summary = append(snap.Summary, childDirectoryDisclosure(a.GetProject(), tainted)...)
						if ref != "" {
							if _, err := load(ref); err != nil {
								return err
							}
						}
						params := map[string]any{}
						groups := make([]string, 0, len(loopPresets))
						for group := range loopPresets {
							groups = append(groups, group)
						}
						sort.Strings(groups)
						for _, group := range groups {
							name := loopPresets[group]
							if name != "" {
								p, err := loadPreset(name)
								if err != nil {
									return err
								}
								params = preset.ApplyToInputs(p, params, group)
							}
						}
						for _, name := range a.GetPassthrough() {
							if v, ok := values[name]; ok {
								params[name] = v
							}
						}
						for name, v := range args {
							params[name] = v.AsInterface()
						}
						if ref != "" {
							if err := addContext(ref, params); err != nil {
								return err
							}
						}
					}
					if a := node.GetLoop(); a != nil && a.GetInline() != nil {
						bodyValues, err := inlineBodyValues("Loop", node.GetId(), a.GetInline(), a.GetArgs(), values, k, tainted)
						if err != nil {
							return err
						}
						if err := walk(a.GetInline(), bodyValues, depth+1); err != nil {
							return err
						}
					}
					if a := model.GetCallLLMArgs(node); a != nil {
						tc := &pb.ToolsConfig{}
						if a.GetToolsConfig() != nil {
							tc = proto.Clone(a.GetToolsConfig()).(*pb.ToolsConfig)
						}
						// Resolve privilege-bearing CEL with the runtime's evaluator, not a
						// bespoke parser. Runtime/event-dependent values that cannot resolve
						// are refused rather than silently omitted from the approval.
						if field := taintedField(&pb.ToolsConfig{PreloadedTools: tc.GetPreloadedTools(), LoadableTools: tc.GetLoadableTools(), Permission: tc.GetPermission(), Spawn: tc.GetSpawn()}, tainted); field != "" {
							return refusedPrecondition(fmt.Sprintf("Agent node %q: tools_config.%s depends on a node output, the trigger event or another run-time value; activation approval requires fixed privilege choices", node.GetId(), field))
						}
						resolved, err := wfcel.ResolveCELFields(tc, runtime.NewCELContextBuilder().WithWorkflow("", k).WithInputs(values))
						if err != nil {
							return refusedPrecondition(fmt.Sprintf("Agent node %q: tools_config does not resolve from the activation's inputs; activation approval requires fixed privilege choices", node.GetId()))
						}
						tc = resolved.(*pb.ToolsConfig)
						declarations := model.CelStringListValue(tc.GetPreloadedTools())
						declarations = append(declarations, model.CelStringListValue(tc.GetLoadableTools())...)
						for _, choice := range append(append([]string{model.CelStringValue(tc.GetPermission())}, declarations...), model.CelStringListValue(tc.GetSpawn())...) {
							if strings.Contains(choice, eventSupplied) || strings.Contains(choice, "{{") {
								return refusedPrecondition("Tool privileges depend on runtime/event values; activation approval requires fixed privilege choices")
							}
						}
						if tc.GetLoadableTools() == nil {
							declarations = append(declarations, "*")
						}
						snap.Summary = append(snap.Summary, "Agent tier: "+tools.NormalizePermission(model.CelStringValue(tc.GetPermission())))
						// A feature-gated tool the owner is not entitled to does
						// not exist for this card: it is not a known tool, and a
						// tag, glob or "*" does not expand to it. Named exactly,
						// it reads as any unknown name does. hidden is asked only
						// of the names the declaration reaches or binds.
						registered := map[string]bool{}
						for _, entry := range tools.GetToolRegistry() {
							registered[entry.Name] = true
						}
						known := func(name string) bool { return registered[name] && !hidden(name) }
						declared := map[string]bool{}
						for _, d := range declarations {
							declared[d] = true
						}
						allowed := slices.DeleteFunc(tools.ExpandToolFilter(declarations, nil), func(name string) bool {
							return hidden(name) && !declared[name]
						})
						sort.Strings(allowed)
						nonCatalog := false
						for _, name := range allowed {
							if !known(name) {
								nonCatalog = true
							}
						}
						// A wildcard or MCP declaration cannot be enumerated: its set
						// is whatever MCP servers and runtime-loaded tools exist when
						// the run starts. Say so plainly instead of refusing, so the
						// person approving decides with the widest reading in front
						// of them.
						if tools.FilterReachesMCP(declarations) || nonCatalog || len(allowed) > 256 {
							shown := make([]string, 0, len(declarations))
							for _, d := range declarations {
								if d == "*" {
									shown = append(shown, "* (every tool)")
								} else {
									shown = append(shown, discloseScope(d))
								}
							}
							sort.Strings(shown)
							snap.Summary = append(snap.Summary, fmt.Sprintf("Agent tool privileges: UNRESTRICTED — this workflow's agent has unrestricted tools: every built-in tool, every MCP server tool and any tool loaded at runtime, including tools added after this approval (declared: %s); agent-chosen action targets: dynamic/unbounded (runtime policy still applies)", strings.Join(shown, ", ")))
						} else {
							snap.Summary = append(snap.Summary, fmt.Sprintf("Agent tool privileges: %s; agent-chosen action target repositories/channels/environments: dynamic/unbounded unless a fixed binding below narrows them (runtime policy still applies)", strings.Join(allowed, ", ")))
						}
						boundTools := make([]string, 0, len(tc.GetTools()))
						for name := range tc.GetTools() {
							boundTools = append(boundTools, name)
						}
						sort.Strings(boundTools)
						for _, name := range boundTools {
							if known(name) {
								snap.Summary = append(snap.Summary, "Fixed tool binding: "+name+"; "+targetDisclosure(tc.GetTools()[name].GetFields(), values, k, tainted))
							}
						}
						entries := model.CelStringListValue(tc.GetSpawn())
						if model.CelStringListIsExpr(tc.GetSpawn()) {
							return refusedPrecondition("Dynamic spawn declarations require explicit fixed choices before activation approval")
						}
						for _, entry := range entries {
							if strings.Contains(entry, "{{") {
								return refusedPrecondition("Dynamic spawn declarations require explicit fixed choices before activation approval")
							}
							if strings.HasPrefix(entry, "spawn:") && tools.ParseSpawnEntry(entry) == nil {
								return refusedPrecondition("Spawn dependencies must enumerate fixed preset choices for activation approval")
							}
							if spawn := tools.ParseSpawnEntry(entry); spawn != nil {
								if _, err := load(spawn.Workflow); err != nil {
									return err
								}
								for _, name := range spawn.Presets {
									p, err := loadPreset(name)
									if err != nil {
										return err
									}
									if err := addContext(spawn.Workflow, preset.ApplyToInputs(p, map[string]any{}, "default")); err != nil {
										return err
									}
								}
							}
						}
					}
				}
				return nil
			}
			if err := walk(w, valuesForContext, 0); err != nil {
				return nil, err
			}
			snap.Summary = append(snap.Summary, fmt.Sprintf("Workflow dependency: %d nodes; complete definition and its literal privileges fingerprinted (literals withheld)", len(w.Nodes)))
		}
		if !progress {
			// Only once no walk can add a context: a definition the
			// validator loaded that nothing handed arguments to (a spawn
			// with no presets, say) is read with its declared defaults.
			// Seeding them earlier walked a child under defaults it never
			// runs with whenever its ref sorted before its parent's
			// (project://pr-review before project://pr-review-main-red).
			for _, k := range keys {
				if len(contexts[k]) == 0 {
					contexts[k] = []map[string]any{runtime.ApplyDefaults(map[string]any{}, loaded[k].GetInputs())}
					progress = true
				}
			}
		}
		if !progress {
			break
		}
	}
	if limitErr != nil {
		return nil, limitErr
	}
	raw, err := json.Marshal(snap.EffectiveInputs)
	if err != nil {
		return nil, err
	}
	if err = account(raw); err != nil {
		return nil, err
	}
	// One line per distinct privilege: resolving per event value repeats
	// every line that does not depend on it.
	seen := map[string]bool{}
	unique := snap.Summary[:0]
	for _, line := range snap.Summary {
		if !seen[line] {
			seen[line] = true
			unique = append(unique, line)
		}
	}
	snap.Summary = unique
	snap.Summary = append(snap.Summary, fmt.Sprintf("%d workflow definitions; %d resolved presets; %d effective inputs. Input/preset values and graph literals withheld. Later workflow edits remain live (not a permanently frozen execution).", len(snap.Workflows), len(snap.Presets), len(snap.EffectiveInputs)))
	return snap, nil
}

// childDirectoryDisclosure says when a child's working directory is chosen at
// run time (`project: {path: '{{ nodes.checkout.path }}'}`). It is not
// resolved at approval: it moves the child within the activation's machine,
// whose authority is disclosed already, and picks no workflow or privilege.
func childDirectoryDisclosure(project *pb.ProjectConfig, tainted map[string]bool) []string {
	if project == nil || !referencesTaintedIn(project, tainted) {
		return nil
	}
	return []string{"Child workflow working directory: chosen at run time on the activation's machine (dynamic/unbounded)"}
}

// inlineBodyValues is what an inline body's expressions read as inputs: values
// under the args it receives, resolved as a ref'd child's are, so the approval
// shows and refuses the privileges the body runs with.
func inlineBodyValues(kind, nodeID string, body *pb.Workflow, args map[string]*structpb.Value, values map[string]any, identity string, tainted map[string]bool) (map[string]any, error) {
	args = runtime.InlineBodyArgs(values, args, body.GetInputs())
	if len(args) == 0 {
		return values, nil
	}
	_, _, resolved, err := resolveChildSelection(kind, nodeID, nil, nil, args, values, identity, tainted)
	if err != nil {
		return nil, err
	}
	params := make(map[string]any, len(resolved))
	for name, v := range resolved {
		params[name] = v.AsInterface()
	}
	bodyValues, _ := runtime.InlineBodyInputs(values, params, body.GetInputs())
	return bodyValues, nil
}

// resolveChildSelection resolves what a workflow or loop node hands its child:
// the child workflow, its presets and its arguments, against the approval's
// inputs. Only those fields pick the child and its inputs, so only they are
// resolved; the node's other config (thread, project, loop items and while)
// routinely reads node outputs and grants nothing. The whole node is still
// fingerprinted.
//
// The ref and presets choose a dependency, so they must be fixed now: one that
// reads a tainted input or a run-time value is refused (referencesTainted),
// never approved for whatever it would resolve to today. An argument that
// reads one is not refused: it reaches the child as the sentinel
// (maskTaintedArgs), where it is tainted in turn, so a child input it feeds is
// disclosed as dynamic, or refused wherever it would choose a privilege. An
// argument that reads only fixed inputs must resolve.
//
// Refusals name the node and the field (declared names, never a value).
func resolveChildSelection(kind, nodeID string, ref *pb.CelString, presets map[string]string, args map[string]*structpb.Value, values map[string]any, identity string, tainted map[string]bool) (string, map[string]string, map[string]*structpb.Value, error) {
	selection := &pb.SubWorkflowArgs{Ref: ref, Presets: presets}
	if field := taintedField(selection, tainted); field != "" {
		return "", nil, nil, refusedPrecondition(fmt.Sprintf("%s node %q: %s depends on a node output, the trigger event or another run-time value, but a child workflow and its presets must resolve before activation approval", kind, nodeID, field))
	}
	eval := runtime.NewCELContextBuilder().WithWorkflow("", identity).WithInputs(values)
	resolved, err := wfcel.ResolveCELFields(selection, eval)
	if err != nil {
		return "", nil, nil, refusedPrecondition(fmt.Sprintf("%s node %q: ref/presets do not resolve from the activation's inputs, but a child workflow and its presets must resolve before activation approval", kind, nodeID))
	}
	selection = resolved.(*pb.SubWorkflowArgs)
	masked := maskTaintedArgs(args, tainted)
	names := make([]string, 0, len(masked))
	for name := range masked {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make(map[string]*structpb.Value, len(masked))
	for _, name := range names {
		arg, err := wfcel.ResolveCELFields(&pb.SubWorkflowArgs{Args: map[string]*structpb.Value{name: masked[name]}}, eval)
		if err != nil {
			return "", nil, nil, refusedPrecondition(fmt.Sprintf("%s node %q: args.%s does not resolve from the activation's inputs, but child inputs that read only inputs must resolve before activation approval", kind, nodeID, name))
		}
		out[name] = arg.(*pb.SubWorkflowArgs).GetArgs()[name]
	}
	return model.CelStringValue(selection.GetRef()), selection.GetPresets(), out, nil
}
