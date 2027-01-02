// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/toolbindings"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// spawnHistory is whether a thread has sub-agents: its own, or inherited by
// branching from the conversation that spawned them.
type spawnHistory struct {
	Own       bool `json:"own,omitempty"`
	Inherited bool `json:"inherited,omitempty"`
}

// requestSource is what a thread's request is assembled from.
type requestSource struct {
	chat    *db.Chat
	thread  string
	history []message.Message
	rtx     RuntimeContext
	args    *reliantv1.CallLLMArgs

	// compaction is set when the thread is being compacted rather than taking
	// a turn: the turn whose request this one must repeat. What a turn reads
	// live and could read differently now (the thread's sub-agents, its group
	// folder, the repos it works in) comes from it, and nothing the turn
	// decides for the thread (its account, its cache TTL) is decided again.
	compaction *turnSnapshot

	// onResolved and onMCPFailure are the turn's announcements, made as the
	// request is assembled. Nil announces nothing.
	onResolved   func(*resolvedLLMCall)
	onMCPFailure func(failedServers []string)
}

// llmRequest is a thread's assembled request: the model and account, the
// system prompts, the tools, and the history with its injected prefix. The
// history is not yet fitted to the model's window (prepare).
type llmRequest struct {
	resolved *resolvedLLMCall
	who      attendance
	// modelID is the concrete model after tag and selector resolution.
	modelID   string
	accountID string
	ceiling   int64
	// compactionThreshold is the token count the loop compacts at.
	compactionThreshold int32

	workingDir    string
	systemPrompts []string
	tools         []tools.Tool
	caps          *tools.Capabilities
	mcpSource     tools.MCPToolsSource
	history       []message.Message

	spawned         spawnHistory
	folder          *groupFolder
	folderStatement *reliantv1.GroupFolderStatement
}

// buildRequest assembles a thread's request. A turn and the compaction that
// follows it both go through here, because a provider's prompt cache is a
// prefix of the exact bytes: a compaction assembled any other way would miss
// it and pay for the whole thread again.
func (a *CallLLMActivity) buildRequest(ctx context.Context, src requestSource) (*llmRequest, error) {
	chat, thread, history, rtx, args := src.chat, src.thread, src.history, src.rtx, src.args

	// Extract options from runtime context
	// Check if this workflow has reached the maximum spawn depth (prevents unbounded recursive spawn)
	spawnDisabled := !tools.SpawnAllowedAtDepth(rtx.SpawnDepth)

	// Resolve tools configuration. There is no separate "are tools enabled"
	// switch: the expanded list IS the answer, and a node that declares nothing
	// expands to nothing. The tool-list assembly below records why a switch
	// derived from field presence was the wrong shape.
	tc := args.GetToolsConfig()
	if chat.GeneralChat {
		// The durable chat profile wins over workflow arguments and presets.
		// In particular, an empty list is not enough if a later preset can
		// add loadable tools, spawn or named connections: only the allowed
		// preloaded names survive (general_chat_tools.go).
		tc = generalChatToolsConfig(tc)
	}

	// Resolve permission level (defaults to mutating when no tools_config)
	permission := tools.PermissionMutating
	if tc != nil && model.CelStringIsSet(tc.GetPermission()) {
		permission = model.CelStringValue(tc.GetPermission())
	}
	// Cap permission to parent's level for spawned workflows.
	// A plan-mode parent should not spawn a child with mutating permission.
	if rtx.ParentPermission != "" && !tools.PermissionAtLeast(rtx.ParentPermission, permission) {
		activity.GetLogger(ctx).Debug("[CallLLM] Capping child permission to parent level",
			"child_permission", permission,
			"parent_permission", rtx.ParentPermission,
			"thread", thread)
		permission = rtx.ParentPermission
	}

	// Model must be provided via workflow inputs
	if !model.CelModelSelectorIsSet(args.GetModel()) {
		return nil, fmt.Errorf("model is required - must be provided via workflow inputs")
	}

	protoModel := model.CelModelSelectorValue(args.GetModel())
	modelSelector := models.ModelSelector{}
	if protoModel != nil {
		modelSelector.ID = protoModel.GetId()
		modelSelector.Tags = protoModel.GetTags()
		modelSelector.Providers = protoModel.GetProviders()
	}
	modelSelector = agentTurnSelector(modelSelector)
	// While the thread is on a fallback model (its own provider hit a usage
	// limit and the chat allows another), that model replaces the selector.
	// The workflow only sets it inside the lease, so this needs no clock.
	if rtx.FallbackModel != "" && rtx.ChatProvider == "" {
		modelSelector = models.ModelSelector{ID: rtx.FallbackModel}
	}

	// Load project and project config via provider abstraction. This happens
	// before model/driver resolution so the registry reflects the project's
	// model config and the working directory can be attached to the driver.
	project, err := a.repo.GetProject(ctx, chat.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("failed to load project: %w", err)
	}
	// General conversations have no checkout or project-scoped configuration,
	// even if a backing project later acquires one.
	var worktreePath string
	// worktreeDaemonID is the daemon that physically owns this worktree's
	// checkout. It is the first input to shell-platform resolution because it
	// is also the first branch of ExecuteTools' daemon routing: whichever
	// daemon will RUN the command is the one whose shell the description must
	// describe.
	var worktreeDaemonID string
	// A thread explicitly bound to main never runs in a group folder.
	var threadBoundToMain bool
	var effectiveWorktree *string
	var worktreeThreadBound bool
	chatPrimary := project
	if !chat.GeneralChat {
		effectiveWorktree, worktreeThreadBound, err = effectiveWorktreeID(ctx, a.repo, chat, thread)
		if err != nil {
			return nil, err
		}
	}
	if effectiveWorktree != nil && !chat.GeneralChat {
		worktree, err := a.repo.GetWorktree(ctx, *effectiveWorktree)
		if err != nil {
			return nil, fmt.Errorf("failed to load worktree %s for chat %s thread %s: %w", *effectiveWorktree, chat.ID, thread, err)
		}
		// Resolve the thread's home before main clears branch routing state:
		// an attached project's main row still belongs to that project.
		if worktreeThreadBound {
			home, err := threadHome(ctx, a.repo, chat, project, worktree.ID)
			if errors.Is(err, errThreadHomeUnchecked) {
				return nil, err
			}
			if err != nil {
				return nil, temporal.NewNonRetryableApplicationError(err.Error(), "TerminalError", err)
			}
			if home != nil {
				project = home
			}
		}
		// The main worktree row mirrors projects.path, the creating
		// machine's: the main checkout is resolved on this turn's machine.
		if worktree.IsMain {
			// Bound to the main row: the main checkout, routed like it.
			threadBoundToMain = worktreeThreadBound
			worktreeThreadBound = false
		} else {
			worktreePath = worktree.Path
			if worktree.DaemonID != nil {
				worktreeDaemonID = *worktree.DaemonID
			}
		}
	}

	// The project's checkout on the machine this turn's tools run on (routed
	// as ExecuteTools routes them), for the prompt's working directory. A
	// machine with no checkout leaves it unset; the tools say why.
	turnSelector := toolDaemonSelector(worktreeDaemonID, threadBoundExplicit(worktreeThreadBound, worktreeDaemonID, chatDaemonSelector(chat, rtx.DaemonSelector)))
	var turnCheckout callCheckout
	// In a project the chat's owner doesn't own, the turn has no machine and
	// an empty project config.
	mayUseMachine := true
	if !chat.GeneralChat {
		why := chatMayUseMachine(ctx, chat, project)
		if machineCheckFailed(why) {
			return nil, fmt.Errorf("check the chat may use a machine for its project: %w", why)
		}
		mayUseMachine = why == nil
	}
	if !chat.GeneralChat && mayUseMachine {
		turnCheckout = resolveCallCheckout(ctx, a.repo, a.machines, chat.UserID, project, turnSelector, worktreePath == "")
	}
	projectPath := turnCheckout.main.Path

	// Determine working directory (prefer worktree path over project path)
	workingDir := projectPath
	if worktreePath != "" {
		workingDir = worktreePath
	}
	checkoutPath := workingDir // keep the effective root separate from tool-relative paths

	// The project config (skills, memory, MCP servers) is the one the machine
	// this turn's tools run on synced: routed as ExecuteTools routes them.
	var projectCfg *cfgpkg.Config
	if !chat.GeneralChat && !mayUseMachine {
		projectCfg = &cfgpkg.Config{}
	} else if !chat.GeneralChat {
		projectCfg, err = a.getProjectConfig(ctx, project,
			configMachine(ctx, a.machines, chat.UserID, toolDaemonSelector(worktreeDaemonID, threadBoundExplicit(worktreeThreadBound, worktreeDaemonID, rtx.DaemonSelector))))
		if err != nil {
			return nil, fmt.Errorf("failed to load project config: %w", err)
		}
	}
	if args.GetExcludeSkillCatalog() || chat.GeneralChat {
		if !chat.GeneralChat && len(model.CelStringListValue(args.GetSkills())) > 0 {
			return nil, fmt.Errorf("exclude_skill_catalog cannot be combined with nonempty skills")
		}
		// The snapshot may be shared across concurrent calls. Filter a shallow
		// copy so all downstream consumers (announcement, forge auto-preload,
		// and skill-tool factory) see no catalog without mutating the snapshot.
		if projectCfg != nil {
			filtered := *projectCfg
			filtered.Skills = nil
			projectCfg = &filtered
		}
	}

	// Explicit per-call overrides from workflow args. Zero values mean "use
	// the model default" — resolveLLMCall (the request-construction path
	// shared with Compact) layers model defaults and reconciles the thinking
	// level against model capabilities the same way for every caller.
	explicitTemperature, explicitThinkingLevel := explicitSamplingOverrides(args)
	var explicitMaxTokens *int64
	if model.CelIntIsSet(args.GetMaxTokens()) {
		v := model.CelIntValue(args.GetMaxTokens())
		explicitMaxTokens = &v
	}

	// Resolve model and driver through the shared request-construction path.
	// When a custom driver resolver is injected (e.g., in tests), it skips
	// registry resolution and probes the resolver for its model.
	who := chatAttendance(ctx, a.repo, a.triggers, chat)
	resolved, err := resolveLLMCall(ctx, a.driverResolver, llmCallSpec{
		UserID:              chat.UserID,
		OrgID:               chatOrgID(chat),
		Attended:            who.attended,
		UnattendedAnySource: who.anySource,
		SessionID:           chat.ID,
		ChatID:              chat.ID,
		TurnStart:           src.compaction == nil && historyStartsTurn(history),
		Background:          src.compaction != nil,
		Selector:            modelSelector,
		RunProviders:        rtx.ProviderPreference,
		ChatProvider:        rtx.ChatProvider,
		ClearProviderPins:   rtx.ClearProviderPins,
		Descendant:          rtx.Descendant,
		PresetModelTags:     rtx.PresetModelTags,
		ChatModel:           chatModelSelector(rtx.ChatModel),
		ThreadModelChosen:   rtx.ThreadModelChosen,
		ThreadID:            thread,
		Routing:             a.routing,
		Failover:            rtx.Failover,
		Temperature:         explicitTemperature,
		ThinkingLevel:       explicitThinkingLevel,
		MaxTokens:           explicitMaxTokens,
		WorkingDir:          workingDir,
		TagPrefsReader:      a.repo,
		Local:               a.localModelSpec(worktreeDaemonID, chat.NoMachine || !mayUseMachine),
		CacheTTL: func(ctx context.Context, provider string) string {
			if src.compaction != nil {
				return a.heldCacheTTL(ctx, chat.ID, thread, provider)
			}
			now := time.Now
			if a.cacheNow != nil {
				now = a.cacheNow
			}
			return a.threadCacheTTL(ctx, chat.ID, thread, provider, now())
		},
	})
	if err != nil {
		return nil, err
	}
	if provider := usageProvider(resolved, resolved.Driver); rtx.CostCapped && !reportsCost(provider) {
		return nil, types.BudgetUnmeasurable("this run has a max_cost_usd budget, and %s does not report what a call costs. %s",
			models.ProviderDisplayName(provider), types.UnmeasurableBudgetAdvice)
	}
	accountID := ""
	if resolved.Account != nil {
		accountID = resolved.Account.Config.AccountID
	}
	if src.onResolved != nil {
		src.onResolved(resolved)
	}

	// Capture the concrete model that will serve this completion so the inline
	// save_message can persist it onto messages.model. This is the resolved
	// model AFTER tag/selector resolution (e.g. "claude-4.8-opus"), not the raw
	// "tags:[flagship]" selector. Prefer the registry definition ID; fall back
	// to the probed model ID when an injected resolver supplied the driver.
	resolvedModelID := ""
	if resolved.Definition != nil {
		resolvedModelID = resolved.Definition.ID
	} else if resolved.Model.ID != "" {
		resolvedModelID = string(resolved.Model.ID)
	}

	if resolved.Definition != nil {
		activity.GetLogger(ctx).Debug("[CallLLM] Resolved model",
			"selector", modelSelector,
			"modelID", resolved.Definition.ID,
			"modelIDWithDriver", resolved.ModelID)
	} else {
		activity.GetLogger(ctx).Debug("[CallLLM] Using injected driver resolver",
			"modelID", resolved.Model.ID)
	}

	// The largest prompt the resolved model accepts from the SELECTED provider.
	// The compaction trigger, the pin cap, the trim backstop and the
	// stored-token-count sanity check all scale from this one number.
	ceiling := promptCeiling(resolved.Definition, resolved.ProviderDriver, resolved.Model)
	effectiveCompactionThreshold := resolveCompactionThreshold(args, resolved.TagCompactionThreshold,
		resolved.Definition, resolved.ProviderDriver, ceiling)

	// Observability: record whether extended reasoning is engaged for this call
	// and at what effort. GPT/codex (and every reasoning driver) only emit
	// reasoning when the request carries a reasoning-effort param, which is
	// derived from the effective, capability-reconciled thinking level
	// (resolved.ThinkingLevel → llm.WithReasoningEffort in resolveLLMCall). An
	// empty thinking level on a reasoning model still engages reasoning at the
	// driver's medium default. Logging this here lets a run confirm reasoning was
	// actually requested (no token values or secrets are logged).
	activity.GetLogger(ctx).Debug("[CallLLM] Reasoning",
		"chatID", chat.ID,
		"modelID", resolvedModelID,
		"provider", resolved.ProviderDriver,
		"canReason", resolved.Model.CanReason,
		"thinkingLevel", resolved.ThinkingLevel,
		"engaged", resolved.Model.CanReason)

	// The node's structured-output tool, if any. It is part of what the model
	// is offered, so the capability set names it too.
	responseToolName := ""
	if rt := args.GetResponseTool(); rt != nil && !chat.GeneralChat {
		responseToolName = model.CelStringValue(rt.GetName())
	}

	// Get available tools (filtered by tools_config). caps is this turn's
	// capability set: the tool array below is built FROM it, and it is
	// recorded in the output so execute_tools enforces exactly what the model
	// was shown (research/TOOL_CAPABILITIES.md).
	var availableTools []tools.Tool
	var caps *tools.Capabilities
	mcpSource := tools.MCPToolsUnrequested
	var bindingScopes toolbindings.Scopes
	var spawned spawnHistory
	if tc == nil {
		// No tools_config is the same statement as an empty one: this node's
		// model calls nothing. Formerly a `toolsEnabled` boolean said this,
		// derived from whether a particular FIELD was set — a second encoding
		// of a fact the expansion below already knows. The two could disagree,
		// and did: when the list field was renamed, the gate kept checking the
		// old name, read every migrated workflow as "no tools", and switched
		// tools off product-wide. A model handed nothing does not error — it
		// narrates the call it wanted in prose — so this surfaced as broken
		// tool rendering and an agent that stopped early, naming neither tools
		// nor the gate. One source of truth now: the list.
		availableTools = []tools.Tool{}
		caps = tools.ResolveCapabilities(tools.CapabilityInputs{
			Permission:   permission,
			NoMachine:    chat.NoMachine,
			ResponseTool: responseToolName,
			Unattended:   rtx.Unattended,
			EndUserRun:   authz.ChatEndUser(chat) != "",
		})
	} else {
		toolFilter := model.CelStringListValue(tc.GetPreloadedTools())
		// spawn_send is only meaningful to an agent that has a counterpart to
		// message: a sub-agent replying to the parent that spawned it, or an
		// orchestrator actually configured to spawn children. A plain root
		// agent has neither, so offering it there is pure tool-surface noise on
		// every request.
		//
		// spawn_stop is narrower still: it only acts on a sub-agent the caller
		// spawned, so it rides canSpawnChildren alone. A sub-agent at
		// tools.MaxSpawnDepth cannot spawn: it has a parent to report to but
		// no children to stop.
		canSpawnChildren := !spawnDisabled && len(model.CelStringListValue(tc.GetSpawn())) > 0
		mailboxReachable := rtx.SpawnDepth > 0 || canSpawnChildren
		// loadable_tools bounds what load_tool may reach, and declaring nothing
		// means nothing: reaching the whole registry is spelled ["*"].
		loadable := model.CelStringListValue(tc.GetLoadableTools())

		// Spawn configs from tools_config.spawn. Workflows at max spawn depth
		// get none, to prevent unbounded recursion. Parsed before resolution
		// because the presets are a resolver input: any preset at all is what
		// offers the spawn tool.
		var spawnConfigs []tools.SpawnFilterConfig
		var spawnPresets []string
		if !spawnDisabled {
			for _, entry := range model.CelStringListValue(tc.GetSpawn()) {
				if spawnConfig := tools.ParseSpawnEntry(entry); spawnConfig != nil {
					spawnConfigs = append(spawnConfigs, *spawnConfig)
					spawnPresets = append(spawnPresets, spawnConfig.Presets...)
				}
			}
		} else {
			activity.GetLogger(ctx).Debug("[CallLLM] Skipping spawn tool for spawn-spawned workflow", "thread", thread)
		}

		// A tool no configuration gives an end user's run, written out by
		// name, is a mistake in the workflow to report.
		if authz.ChatEndUser(chat) != "" {
			named := tools.ResolveToolAccess(toolFilter, loadable, nil).Named
			named = slices.DeleteFunc(named, func(name string) bool { return !slices.Contains(writtenTools(rtx.Written), name) })
			if refusal := tools.EndUserNamingRefusal(named); refusal != "" {
				return nil, stepConfigFailed(refusal)
			}
		}

		// MCP discovery runs on the run's daemon, resolved the way
		// ExecuteTools resolves it: node/workflow selector over the worktree's
		// owning daemon over default resolution.
		toolCtx := toolexec.WithDaemonSelector(ctx, toolDaemonSelector(worktreeDaemonID, threadBoundExplicit(worktreeThreadBound, worktreeDaemonID, rtx.DaemonSelector)))
		toolsResult := a.getAvailableTools(toolCtx, chat, workingDir, worktreeDaemonID, projectCfg, toolRequest{
			MachineRefused:   !mayUseMachine,
			Preloaded:        toolFilter,
			Loadable:         loadable,
			Permission:       permission,
			Thread:           thread,
			Grants:           rtx.ToolGrants,
			MailboxReachable: mailboxReachable,
			CanSpawnChildren: canSpawnChildren,
			SpawnDepthMaxed:  spawnDisabled,
			SpawnPresets:     spawnPresets,
			ResponseTool:     responseToolName,
			Unattended:       rtx.Unattended,
			NamedConnections: namedConnections(args),
			// Latched above, before anything was assembled: the memory
			// tools are the ambient memory's back door (D7).
			ExcludeAmbientMemory: rtx.ExcludeAmbientMemory,
			Withheld:             resolved.WithheldTools,
			SpawnHistory:         src.compaction.spawnHistory(),
			Written:              rtx.Written,
		})
		spawned = toolsResult.SpawnHistory
		availableTools = toolsResult.Tools
		caps = toolsResult.Capabilities
		mcpSource = toolsResult.MCPSource

		// Emit warning to chat if MCP servers failed to load
		if len(toolsResult.FailedMCPServers) > 0 && src.onMCPFailure != nil {
			src.onMCPFailure(toolsResult.FailedMCPServers)
		}

		for _, spawnConfig := range spawnConfigs {
			if spawnTool := a.getSpawnToolFromFilterConfig(ctx, spawnPresetSource{projectID: chat.ProjectID, daemonID: launchRunMachine(chat), pin: rtx.CatalogPin}, spawnConfig, rtx.SpawnDepth); spawnTool != nil {
				availableTools = append(availableTools, spawnTool)
				activity.GetLogger(ctx).Debug("[CallLLM] Added spawn tool from tools_config",
					"workflow", spawnConfig.Workflow,
					"presets", spawnConfig.Presets)
			}
		}

		// Bind configured parameters onto the tools before the driver ever
		// sees them. This is the chokepoint: below here the list goes to
		// ParamSchema(), so a parameter bound at any scope is removed from
		// what the model is offered, and a parameter left open is not.
		//
		// It runs after spawn tools are appended so the spawn tool is
		// bindable too, and before the response tool is appended because a
		// response tool is a per-node structured-output shape rather than a
		// registry tool anyone can configure globally.
		bindingScopes = a.resolveToolBindingScopes(ctx, chat.UserID, tc)
		availableTools = applyToolBindings(ctx, availableTools, bindingScopes)
		if caps.EndUserRun {
			availableTools = tools.HideEndUserParams(availableTools)
		}
	}

	// Add custom response tool defined in the workflow
	// This is outside the tools check because response tools are for structured output,
	// not general tool calling. tools: false should disable MCP/regular tools, not response tools.
	if rt := args.GetResponseTool(); rt != nil && !chat.GeneralChat {
		// Convert proto V2ResponseTool to tools.ResponseToolDefinition
		var schema map[string]interface{}
		if rt.GetSchema() != nil {
			schema = rt.GetSchema().AsMap()
		}
		rtName := model.CelStringValue(rt.GetName())
		rtDesc := model.CelStringValue(rt.GetDescription())
		responseTool := tools.NewResponseTool(tools.ResponseToolDefinition{
			Name:        rtName,
			Description: rtDesc,
			Schema:      schema,
		})
		availableTools = append(availableTools, responseTool)
		activity.GetLogger(ctx).Debug("[CallLLM] Added response tool", "name", rtName)
	}

	// The tool array is final. Record exactly what it carries as this turn's
	// offered set: a factory that declined to build a tool is not offered,
	// and the spawn and response tools appended above are. Recorded before
	// the system prompts, which say what this turn may do from the same set.
	caps.RecordOffered(toolNames(availableTools))
	// And what it binds, from the same array: a parameter hidden from the
	// model here is the parameter execute_tools merges over its call. The
	// tool instances bound above only shape the schema — the executor builds
	// a fresh tool for every call.
	caps.RecordBoundParams(toolbindings.WithShellLimits(toolbindings.Recorded(availableTools, bindingScopes), bindingScopes))

	// The server's own skills go with tools only some callers have, so they
	// join the catalog once this turn's reach is known.
	if !chat.GeneralChat && !args.GetExcludeSkillCatalog() {
		projectCfg = withServerSkills(projectCfg, caps)
	}

	// Generate system prompts
	// Always include base prompts for the driver (claude-code requires specific prompts for sk-ant-oat keys)

	// Repos drive the multi-repo hint in the system prompt. Failures here are
	// non-fatal — the prompt just omits the hint.
	var repos []*core.Repo
	if !chat.GeneralChat {
		repos, _ = a.repo.ListReposByProject(ctx, project.ID)
	}

	// A chat with several projects: its file, search and shell tools take
	// `project`, and the prompt says which projects there are. A group chat
	// working in its own workspace of its primary (its main checkout, or its
	// branch workspace when it works on branches) works from its folder of
	// every project's workspace instead, when the machine could make it
	// (chat_group_folder.go): that folder is the working directory the
	// prompt states. A chat with one project gets exactly the tools and
	// prompt it always did (the prompt prefix is cached).
	projects := homedAt(chatProjects(ctx, a.chatProjects, a.repo, chat, chatPrimary), project.ID)
	var projectCheckouts []callCheckout
	var folder *groupFolder
	var folderStatement *reliantv1.GroupFolderStatement
	var scope groupScope
	promptWorktreePath := worktreePath
	if !chat.GeneralChat && len(projects) > 1 {
		projectCheckouts = chatProjectCheckouts(ctx, a.repo, a.machines, chat, projects, turnCheckout, turnCheckout.pin(turnSelector))
		// Match execute_tools: the chat's own workspace can use its folder;
		// a thread's workspace or an explicit run path cannot.
		chatRoot := worktreePath
		if chatRoot == "" {
			chatRoot = projectPath
		}
		runPath := groupRunPath(chat, rtx.ProjectPath, turnCheckout, worktreePath)
		inChatWorkspace := !worktreeThreadBound && !threadBoundToMain && (chatRoot == "" || samePath(turnCheckout.path(runPath, worktreePath), chatRoot))
		inPrimaryMain := inChatWorkspace && worktreePath == ""
		if mayUseMachine && inChatWorkspace && chatRoot != "" {
			if src.compaction != nil {
				folder, folderStatement = statedGroupFolder(chat, projects, projectCheckouts, src.compaction.GroupFolder)
			} else {
				folder, folderStatement = a.turnGroupFolder(ctx, chat, chat.UserID, turnCheckout.pin(turnSelector), turnCheckout.daemonID, projects, projectCheckouts)
			}
		}
		if folder != nil {
			promptWorktreePath = folder.path
		}
		scope = chatGroupScope(chat, folder, inPrimaryMain)
	}

	systemPrompts := a.getSystemPrompts(
		chat,
		projectPath,
		promptWorktreePath,
		projectCfg,
		repos,
		celStringValuePtr(args.GetSystemPrompt()),
		caps.CanLoad(tools.ToolWorktree),
		caps.CanLoad(tools.ToolListWork),
	)
	if note := subAgentScratchNote(chat, rtx.Thread, rtx.SpawnDepth, projectPath != "" || worktreePath != ""); !chat.GeneralChat && note != "" {
		systemPrompts = append(systemPrompts, note)
	}
	if note := ownFilesNote(chat, rtx.Thread, bindingScopes, projectPath != "" || worktreePath != ""); !chat.GeneralChat && note != "" {
		systemPrompts = append(systemPrompts, note)
	}
	if chat.NoMachine && !chat.GeneralChat {
		systemPrompts = append(systemPrompts, noMachineNotes(caps, projectGitHubRepos(project, repos))...)
	}
	if chat.GeneralChat && len(caps.Offered) > 0 {
		systemPrompts = append(systemPrompts, generalChatToolsNote)
	}
	if note := bugReportNote(caps); note != "" {
		systemPrompts = append(systemPrompts, note)
	}

	// Set deferred tools on the load_tool so its description advertises them
	if len(availableTools) > 0 {
		if deferred := caps.Deferred(); len(deferred) > 0 {
			for _, t := range availableTools {
				if u, ok := t.(interface{ Unwrap() any }); ok {
					if inner, ok := u.Unwrap().(tools.DeferredToolsAware); ok {
						inner.SetDeferredTools(deferred)
						break
					}
				}
			}
		}
	}

	if !chat.GeneralChat && len(projects) > 1 {
		availableTools = withChatProjectParam(availableTools, projects, scope)
		systemPrompts = append(systemPrompts, a.chatProjectsNote(ctx, projects, projectCheckouts, folder, scope, caps.CanLoad(tools.ToolWorktree)))
		activity.GetLogger(ctx).Debug("[CallLLM] Chat has several projects; tools take `project`", "chatID", chat.ID, "projects", len(projects))
	}

	// A Temporal retry sends exactly the prompts the failed attempt sent. There
	// is deliberately no "your last response was cut off" reminder: the
	// failures that reach a retry are dropped connections, idle/stall
	// timeouts and provider errors, none of which the model caused or can fix
	// by changing its answer. A turn that genuinely hits max_tokens finishes
	// successfully and is never retried here. Rewriting the system prompt on
	// retry also changed the first, cached system block, so every retry paid
	// for a full prompt-cache miss on top of the failure.

	// Build prefix messages that appear before conversation history:
	// 1. Memory (reliant.md) — global/project context
	// 2. Recommended skill bodies from active preset(s)
	// These are NOT saved to DB — re-injected each turn so the Anthropic
	// cache handles deduplication.
	var prefix []message.Message
	// This excludes only automatic memory injection, not bootstrap prompts,
	// history, explicit skills/messages or tool access. An inherited exclusion
	// cannot be undone by this call's default/false value.
	excludeAmbientMemory := chat.GeneralChat || rtx.ExcludeAmbientMemory || args.GetExcludeAmbientMemory()
	var memoryContent string
	if !excludeAmbientMemory {
		memoryContent = formatStoredMemories(projectCfg)
	} else if projectCfg != nil {
		// The sandbox capability note shares the memory block historically,
		// but is harness guidance, not user memory. Keep it under exclusion.
		memoryContent = daemonRuntimeLimitationNote(projectCfg.DaemonRuntimeType)
	}
	if memoryContent != "" {
		prefix = append(prefix, message.Message{
			Role:  message.System,
			Parts: []message.ContentPart{message.TextContent{Text: memoryContent}},
		})
	}
	// Per-repo memory: eagerly inject sub-repo reliant.md content from the
	// config snapshot, within a share of this model's window (see
	// repoMemoryBudgetFraction). Sorted by repo name for prefix-cache
	// stability. When the memories are large, only the repos this thread
	// works in are sent in full and the rest are indexed
	// (formatScopedRepoMemoryMessages).
	if !excludeAmbientMemory && projectCfg != nil && len(projectCfg.RepoMemories) > 0 {
		budget := repoMemoryBudgetChars(ceiling)
		var full []string // nil: every repo memory in full
		if indexesRepoMemories(projectCfg.RepoMemories) {
			keys := make([]string, 0, len(projectCfg.RepoMemories))
			for k := range projectCfg.RepoMemories {
				keys = append(keys, k)
			}
			var workedIn []string
			if src.compaction == nil {
				workedIn = reposWorkedIn(history, keys, repos, projectPath, checkoutPath, workingDir)
			}
			full = a.fullMemoryRepos(ctx, chat.ID, thread, workedIn)
		}
		memMsgs, omitted := formatScopedRepoMemoryMessages(projectCfg.RepoMemories, full, budget)
		if len(memMsgs) > 0 {
			prefix = append(prefix, memMsgs...)
		}
		if len(omitted) > 0 {
			repoMemoryOmissions.warn(chat.ProjectID, omitted, budget)
		}
	}
	// Core memory (L1): the facts Reliant remembers for this person, project
	// and org, after the rule files and under the same exclusion. It is
	// chosen once per context window, so these bytes do not change between
	// the window's turns and the prompt cache holds.
	if !excludeAmbientMemory {
		if core := a.coreMemoryMessage(ctx, chat, thread, rtx, ceiling); core != nil {
			prefix = append(prefix, *core)
		}
	}
	if len(prefix) > 0 {
		history = append(prefix, history...)
	}

	// Preloaded skills for THIS call_llm node, declared on args.skills (the
	// unified skill param — presets feed it through their own `skills` param, and
	// a node can also declare it directly for per-phase preloading). The resolved
	// skills are seeded as ONE user turn that reproduces each body verbatim under
	// an explicit harness attribution, where the body is byte-identical to the
	// agent loading the skill by hand (tools.LoadSkillForInjection reuses the
	// skill tool's own resolver). The model reads a preloaded skill as something
	// the harness handed it, NOT as a tool call it made — see
	// preloadedSkillsPreamble for the run that made that distinction load-bearing.
	// The turn is EPHEMERAL — re-seeded each turn, never persisted, so the
	// Anthropic prompt cache dedups the repeated prefix.
	//
	// The seed is spliced in immediately AFTER the first user turn in history, so
	// it sits next to the brief that named the skills. The requested-vs-injected
	// counts are logged whenever skills were requested (even when zero resolve) so
	// a silent no-op — a path that doesn't resolve against the catalog, or a
	// skills arg that never resolved from CEL to a literal — shows up in the logs
	// instead of looking like the agent simply chose to load the same skills by
	// hand.
	requestedSkills := model.CelStringListValue(args.GetSkills())
	if chat.GeneralChat {
		requestedSkills = nil
	}
	// In a forge project, an agent that preloads skills and writes files also
	// gets forge's own start-here skill — see withForgeStartHere for the rule
	// and why.
	var harnessSkills []string
	if projectCfg != nil {
		requestedSkills, harnessSkills = withForgeStartHere(requestedSkills, projectCfg.Skills, offersFileWrites(availableTools))
	}
	if len(requestedSkills) > 0 {
		seededMsgs, injectedSkills, oversizedSkills, missingSkills := buildSeededSkillMessages(projectCfg, requestedSkills)
		catalogSize := 0
		snapshotSynced := false
		if projectCfg != nil {
			catalogSize = len(projectCfg.Skills)
			snapshotSynced = projectCfg.SnapshotSynced
		}
		// Retryable only while no daemon has pushed a snapshot — see
		// preloadSkillMissError, which is where that split lives and is tested.
		if err := preloadSkillMissError(snapshotSynced, catalogSize, requestedSkills, missingSkills); err != nil {
			return nil, err
		}
		if len(missingSkills) > 0 {
			activity.GetLogger(ctx).Warn("[CallLLM] Preloaded skills do not exist in this project's catalog",
				"chatID", chat.ID,
				"missing", missingSkills,
				"requested", len(requestedSkills),
				"catalogSize", catalogSize)
		}
		if len(seededMsgs) > 0 {
			history = insertSeededMessagesAfterFirstUserTurn(history, seededMsgs)
		}
		activity.GetLogger(ctx).Debug("[CallLLM] Preload skills",
			"chatID", chat.ID,
			"requested", len(requestedSkills),
			"injected", len(injectedSkills),
			"skills", requestedSkills,
			"harnessAdded", harnessSkills,
			"catalogSize", catalogSize)
		// Oversize skills degrade every turn that preloads them, so they are
		// surfaced as a warning rather than folded into the info line.
		if len(oversizedSkills) > 0 {
			activity.GetLogger(ctx).Warn("[CallLLM] Preloaded skills exceed delivery budget and were truncated",
				"chatID", chat.ID,
				"skills", oversizedSkills,
				"budgetBytes", tools.MaxSkillBodySize)
		}
	}

	return &llmRequest{
		resolved: resolved, who: who, modelID: resolvedModelID, accountID: accountID, ceiling: ceiling,
		compactionThreshold: effectiveCompactionThreshold,
		workingDir:          workingDir, systemPrompts: systemPrompts, tools: availableTools, caps: caps, mcpSource: mcpSource,
		history: history, spawned: spawned, folder: folder, folderStatement: folderStatement,
	}, nil
}

// prepare fits history, the request's own with whatever the caller appended to
// it, to what the provider accepts. The recovery it returns resends the same
// request smaller when the provider refuses it as too long.
func (r *llmRequest) prepare(ctx context.Context, chatID, thread string, history []message.Message) ([]message.Message, *contextOverflowRecovery, error) {
	if err := validateToolNamesForLLMRequest(r.tools); err != nil {
		activity.GetLogger(ctx).Error("[CallLLM] Tool name invariant violation before LLM request",
			"chatID", chatID,
			"thread", thread,
			"error", err,
			"toolNames", summarizeToolNamesForLogging(r.tools))
		return nil, nil, fmt.Errorf("tool name invariant violation: %w", err)
	}

	// Standard pre-request history transforms (shared with Compact):
	// flatten tool blocks when the request carries no tools, trim to fit the
	// context window, and normalize roles for API compatibility. The trim
	// backstop threshold scales with the prompt ceiling, matching the
	// compaction trigger above.
	// Reasoning another account of the same provider produced is unverifiable
	// here (Codex/OpenAI envelopes are organisation-bound): drop it before the
	// request rather than learn that from a 400.
	history = stripForeignReasoning(history, models.DriverID(r.resolved.ProviderDriver), r.accountID)
	// Snapshot before the trim, so a request the provider refuses as too long
	// can be resent trimmed further (contextOverflowRecovery).
	overflowRecovery := newContextOverflowRecovery(chatID, r.resolved.ProviderDriver, r.modelID, history, r.systemPrompts, r.tools, r.ceiling)
	history = overflowRecovery.sending(prepareHistoryForLLM(chatID, history, r.systemPrompts, r.tools, r.ceiling))
	return history, overflowRecovery, nil
}

// failedCall describes the request to AccountRouting.providerFailure.
func (r *llmRequest) failedCall(chat *db.Chat, thread string, policy types.FailoverPolicy) usageLimitContext {
	scope := llmCallSpec{UserID: chat.UserID, OrgID: chatOrgID(chat), Attended: r.who.attended, UnattendedAnySource: r.who.anySource}.scope()
	return usageLimitContext{
		Scope: scope, ThreadID: thread, Driver: models.DriverID(r.resolved.ProviderDriver),
		ModelID: definitionID(r.resolved.Definition), Account: r.resolved.Account, Policy: policy,
		ChatID: chat.ID, Plan: r.resolved.plan,
	}
}

// withServerSkills is cfg with the server's own skills that caps can use
// (tools.WithServerSkills). The config may be shared between calls, so it is
// copied when anything is added.
func withServerSkills(cfg *cfgpkg.Config, caps *tools.Capabilities) *cfgpkg.Config {
	var have []cfgpkg.StoredSkill
	if cfg != nil {
		have = cfg.Skills
	}
	skills := tools.WithServerSkills(have, caps)
	if len(skills) == len(have) {
		return cfg
	}
	var out cfgpkg.Config
	if cfg != nil {
		out = *cfg
	}
	out.Skills = skills
	return &out
}
