// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// turnSnapshotWriteTimeout bounds the write: a slow database costs the thread
// a compaction, never a turn. A variable so a test can shorten it.
var turnSnapshotWriteTimeout = 2 * time.Second

// turnSnapshot is what a thread's last served turn built its request from,
// beyond what the database holds: the compaction that follows repeats that
// request (requestSource.compaction).
//
// Its runtime part is an allowlist, not a copy of RuntimeContext, which
// carries the user's JWT, approvals and other per-call state. A field added
// there reaches a snapshot only when it is added here.
type turnSnapshot struct {
	Args         *reliantv1.CallLLMArgs
	Runtime      turnRuntime
	SpawnHistory spawnHistory
	GroupFolder  *reliantv1.GroupFolderStatement
}

type turnRuntime struct {
	ExcludeAmbientMemory bool                   `json:"exclude_ambient_memory,omitempty"`
	MemoryPolicy         *types.RunMemoryPolicy `json:"memory_policy,omitempty"`
	SpawnDepth           int                    `json:"spawn_depth,omitempty"`
	ParentPermission     string                 `json:"parent_permission,omitempty"`
	ToolGrants           []string               `json:"tool_grants,omitempty"`
	Unattended           bool                   `json:"unattended,omitempty"`
	CatalogPin           string                 `json:"catalog_pin,omitempty"`
	ProjectPath          string                 `json:"project_path,omitempty"`
	DaemonSelector       *types.DaemonSelector  `json:"daemon_selector,omitempty"`
	// Written is what the turn's node wrote, on an end user's run: which
	// tools it has by name (RuntimeContext.Written).
	Written *types.WrittenConfig `json:"written,omitempty"`

	// What the turn's model was resolved with (forCompaction).
	ProviderPreference []string           `json:"provider_preference,omitempty"`
	ChatProvider       string             `json:"chat_provider,omitempty"`
	Descendant         bool               `json:"descendant,omitempty"`
	PresetModelTags    []string           `json:"preset_model_tags,omitempty"`
	ChatModel          *types.ModelChoice `json:"chat_model,omitempty"`
	ThreadModelChosen  bool               `json:"thread_model_chosen,omitempty"`
}

// newTurnSnapshot is the snapshot of a turn that sent req. The turn's own
// input (injected messages, a continuation) and its compaction threshold are
// not part of the thread's request, so they are left out.
func newTurnSnapshot(rtx RuntimeContext, args *reliantv1.CallLLMArgs, req *llmRequest) *turnSnapshot {
	args = proto.Clone(args).(*reliantv1.CallLLMArgs)
	args.Messages, args.ContinueTurn, args.Continuation, args.CompactionThreshold = nil, nil, nil, nil
	return &turnSnapshot{
		Args:         args,
		SpawnHistory: req.spawned,
		GroupFolder:  req.folderStatement,
		Runtime: turnRuntime{
			ExcludeAmbientMemory: rtx.ExcludeAmbientMemory,
			MemoryPolicy:         rtx.MemoryPolicy,
			SpawnDepth:           rtx.SpawnDepth,
			ParentPermission:     rtx.ParentPermission,
			ToolGrants:           rtx.ToolGrants,
			Unattended:           rtx.Unattended,
			CatalogPin:           rtx.CatalogPin,
			ProjectPath:          rtx.ProjectPath,
			DaemonSelector:       rtx.DaemonSelector,
			Written:              rtx.Written,
			ProviderPreference:   rtx.ProviderPreference,
			ChatProvider:         rtx.ChatProvider,
			Descendant:           rtx.Descendant,
			PresetModelTags:      rtx.PresetModelTags,
			ChatModel:            rtx.ChatModel,
			ThreadModelChosen:    rtx.ThreadModelChosen,
		},
	}
}

// spawnHistory is the turn's, nil for no snapshot.
func (s *turnSnapshot) spawnHistory() *spawnHistory {
	if s == nil {
		return nil
	}
	return &s.SpawnHistory
}

// storedTurnSnapshot is a turnSnapshot's JSON.
type storedTurnSnapshot struct {
	Args         json.RawMessage `json:"args"`
	Runtime      turnRuntime     `json:"runtime"`
	SpawnHistory spawnHistory    `json:"spawn_history"`
	GroupFolder  json.RawMessage `json:"group_folder,omitempty"`
}

// encode renders s the same way on every build: protojson varies its
// whitespace between builds, and the store skips an unchanged snapshot by
// comparing its text.
func (s *turnSnapshot) encode() (string, error) {
	stored := storedTurnSnapshot{Runtime: s.Runtime, SpawnHistory: s.SpawnHistory}
	var err error
	if stored.Args, err = compactProtoJSON(s.Args); err != nil {
		return "", fmt.Errorf("encode the turn's arguments: %w", err)
	}
	if s.GroupFolder != nil {
		if stored.GroupFolder, err = compactProtoJSON(s.GroupFolder); err != nil {
			return "", fmt.Errorf("encode the turn's group folder: %w", err)
		}
	}
	raw, err := json.Marshal(stored)
	return string(raw), err
}

func compactProtoJSON(m proto.Message) (json.RawMessage, error) {
	raw, err := protojson.Marshal(m)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// decodeTurnSnapshot reads a stored snapshot. A field of a newer release is
// ignored: a rollback reads what the release after it wrote.
func decodeTurnSnapshot(raw string) (*turnSnapshot, error) {
	var stored storedTurnSnapshot
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, fmt.Errorf("read the thread's last request: %w", err)
	}
	s := &turnSnapshot{Args: &reliantv1.CallLLMArgs{}, Runtime: stored.Runtime, SpawnHistory: stored.SpawnHistory}
	lenient := protojson.UnmarshalOptions{DiscardUnknown: true}
	if err := lenient.Unmarshal(stored.Args, s.Args); err != nil {
		return nil, fmt.Errorf("read the thread's last request's arguments: %w", err)
	}
	if len(stored.GroupFolder) > 0 {
		s.GroupFolder = &reliantv1.GroupFolderStatement{}
		if err := lenient.Unmarshal(stored.GroupFolder, s.GroupFolder); err != nil {
			return nil, fmt.Errorf("read the thread's last request's group folder: %w", err)
		}
	}
	return s, nil
}

// recordTurnSnapshot keeps s as the thread's last served request. It runs
// after the provider served the turn, so a turn that failed on a broken model
// never replaces one that worked, and outlives the turn's cancellation. A
// failure is only logged: the turn is done, and the thread keeps its previous
// snapshot.
func (a *CallLLMActivity) recordTurnSnapshot(ctx context.Context, chatID, thread string, s *turnSnapshot) {
	if a.turns == nil || thread == "" || !activity.IsActivity(ctx) {
		return
	}
	// The dispatch time is the same for every attempt, so a late retry of an
	// older turn is older than the turn that followed it.
	turnAt := activity.GetInfo(ctx).ScheduledTime
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnSnapshotWriteTimeout)
	defer cancel()
	raw, err := s.encode()
	if err == nil {
		err = a.turns.PutThreadRequestSnapshot(writeCtx, thread, raw, turnAt)
	}
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not record the turn's request; the thread's compaction repeats an earlier one",
			"chatID", chatID, "thread", thread, "error", err)
	}
}

// forCompaction is the run and the arguments a compaction dispatched with live
// repeats the turn with.
//
// What shaped the turn's prompt and tools is the snapshot's. Who serves it is
// decided now: live carries the chat's provider binding, fallback lease and
// failover policy. While the binding is the turn's, the model is resolved from
// exactly what the turn's was. Once the user has moved the chat to another
// provider, the thread's next turn runs on the chat's current model there, and
// so does its compaction.
func (s *turnSnapshot) forCompaction(live RuntimeContext) (RuntimeContext, *reliantv1.CallLLMArgs) {
	turn, rtx, args := s.Runtime, live, s.Args

	rtx.ExcludeAmbientMemory = live.ExcludeAmbientMemory || turn.ExcludeAmbientMemory
	rtx.MemoryPolicy = turn.MemoryPolicy
	rtx.SpawnDepth = turn.SpawnDepth
	rtx.ParentPermission = turn.ParentPermission
	rtx.ToolGrants = turn.ToolGrants
	rtx.Unattended = turn.Unattended
	rtx.CatalogPin = turn.CatalogPin
	rtx.ProjectPath = turn.ProjectPath
	rtx.DaemonSelector = turn.DaemonSelector
	rtx.Written = turn.Written

	rtx.Descendant = live.Descendant || turn.Descendant
	if live.ManualFallback {
		return rtx, args // the lease names the model and its provider
	}
	if live.ChatProvider == turn.ChatProvider {
		rtx.ProviderPreference = turn.ProviderPreference
		rtx.PresetModelTags = turn.PresetModelTags
		rtx.ChatModel = turn.ChatModel
		rtx.ThreadModelChosen = turn.ThreadModelChosen
		return rtx, args
	}
	// An unbound turn records no Descendant; a sub-agent's depth says it.
	rtx.Descendant = rtx.Descendant || turn.SpawnDepth > 0
	rtx.ThreadModelChosen = live.ThreadModelChosen || turn.ThreadModelChosen
	if len(rtx.PresetModelTags) == 0 {
		rtx.PresetModelTags = turn.PresetModelTags
	}
	if choice := live.ChatModel; !rtx.Descendant && choice != nil {
		args = proto.Clone(args).(*reliantv1.CallLLMArgs)
		args.Model = &reliantv1.CelModelSelector{Value: &reliantv1.CelModelSelector_Literal{Literal: &reliantv1.ModelSelector{
			Id: choice.ID, Tags: slices.Clone(choice.Tags), Providers: slices.Clone(choice.Providers),
		}}}
	}
	return rtx, args
}
