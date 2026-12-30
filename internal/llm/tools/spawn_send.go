// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type SpawnSendParams struct {
	AgentID string `json:"agent_id" jsonschema:"required,description=The agent_id (thread id) to send a message to: one of your sub-agents or your own parent. An unambiguous prefix of at least 4 characters is accepted. 'parent' names your own parent."`
	Subject string `json:"subject" jsonschema:"required,description=A one-line summary of the message (at most 100 characters\\, no line breaks). The transcript shows the message collapsed to this line\\, so say what it is about: 'Auth refactor done: 3 files changed' or 'Blocked: need the staging DB URL'"`
	Message string `json:"message" jsonschema:"required,description=The full message to deliver"`
}

// spawnSendParentAlias is the agent_id that names the caller's own parent.
const spawnSendParentAlias = "parent"

// spawnSendMaxSubjectRunes caps spawn_send's subject: it is rendered as one
// line in the transcript, so anything longer belongs in the message.
const spawnSendMaxSubjectRunes = 100

const (
	SpawnSendToolName    = "spawn_send"
	spawnSendDescription = `Send a message to a running sub-agent you spawned, or to your own parent agent.

THE RECEIPT IS HONEST — READ IT LITERALLY:
This QUEUES the message for delivery at the target's next turn. It does NOT
mean the target has read it, and it does NOT mean the target has acted on it.
Do not proceed as though your instruction has already taken effect — if you
need to know whether it landed, check back with spawn_status or wait for a
response.

v1 is parent ↔ child only: you may message a direct sub-agent (a spawn of
this thread) or your own parent. agent_id "parent" always names your parent,
even when you were never given its id. Messaging a sibling or unrelated agent
is rejected.

A sub-agent of yours that stopped on an error is not finished: your message
resumes it where it stopped, and it reads the message at its first turn.

If the target has finished (completed, or stopped by the user), this FAILS
rather than silently doing nothing — use spawn(agent_id=...) to resume it
instead.

SUBJECT AND MESSAGE:
Every message needs a short one-line subject (at most 100 characters) as well
as the message itself. The chat shows agent-to-agent messages collapsed to
their subject, so make it say what the message is about ("Tests pass; PR
ready for review", "Blocked: need the staging DB URL"); put the detail in
message.`
)

// AgentMessageNotifier wakes the workflow that owns a thread after a message
// has been queued into that thread's mailbox.
//
// Declared here as a one-method interface rather than taking a Temporal
// client, because a tool has no business knowing what a workflow engine is:
// the implementation lives next to the wiring (internal/workflow), and tests
// substitute a recorder. A nil notifier is valid and means "no way to ring
// the doorbell here" — the daemon runtime builds a factory with no Temporal
// connection at all, and spawn_send must keep working there.
type AgentMessageNotifier interface {
	// NotifyAgentMessageQueued is best-effort by contract: the mailbox row
	// is already durable when it is called, so an error means a late
	// delivery, never a lost message.
	NotifyAgentMessageQueued(ctx context.Context, chatID, toThreadID string)
}

type spawnSendTool struct {
	repo     spawnSendStore
	mailbox  SpawnMailbox
	tree     SpawnTree
	notifier AgentMessageNotifier
}

// NewSpawnSendTool builds the spawn_send tool.
func NewSpawnSendTool(deps SpawnSendDeps) Tool {
	return NewToolWrapper[SpawnSendParams, ToolResponse](&spawnSendTool{repo: deps.Store, mailbox: deps.Mailbox, tree: deps.Tree, notifier: deps.Notifier})
}

func (s *spawnSendTool) Name() string {
	return SpawnSendToolName
}

func (s *spawnSendTool) Description() string {
	return spawnSendDescription
}

func (s *spawnSendTool) RequiresPermission(params SpawnSendParams) (bool, error) {
	return false, nil
}

func (s *spawnSendTool) Execute(rctx *rctx.ToolContext, params SpawnSendParams) (ToolResponse, error) {
	if s.repo == nil || s.mailbox == nil || s.tree == nil {
		return NewTextErrorResponse("This tool requires a database connection and is not available in daemon-only mode"), nil
	}
	threadID := rctx.Thread
	if threadID == "" {
		return NewTextErrorResponse("Thread context required"), nil
	}
	if params.AgentID == "" {
		return NewTextErrorResponse("agent_id is required"), nil
	}
	subject, problem := normalizeSpawnSendSubject(params.Subject)
	if problem != "" {
		return NewTextErrorResponse(problem), nil
	}
	if params.Message == "" {
		return NewTextErrorResponse("message is required"), nil
	}
	parentID := ""
	if caller, callerErr := s.repo.GetThread(rctx.Context, threadID); callerErr == nil && caller != nil {
		parent, err := spawnParentInChat(rctx, s.repo, caller)
		if err != nil {
			return NewTextErrorResponse(err.Error()), nil
		}
		parentID = parent
	}
	// "parent" names the caller's own parent: a sub-agent is not always told
	// its parent's id, and without the alias it had no way to answer.
	if strings.EqualFold(strings.TrimSpace(params.AgentID), spawnSendParentAlias) {
		if parentID == "" {
			return NewTextErrorResponse(`agent_id "parent" names this agent's parent, and this agent has none: it is a top-level chat, not a sub-agent.`), nil
		}
		params.AgentID = parentID
	}
	resolved, err := resolveSpawnAgentID(rctx, s.tree, threadID, params.AgentID, parentID)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	params.AgentID = resolved
	if params.AgentID == threadID {
		return NewTextErrorResponse("agent_id cannot be this thread itself"), nil
	}

	relationship, err := spawnSendRelationship(rctx, s.tree, s.repo, threadID, params.AgentID)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	if relationship == spawnRelationshipNone {
		if inherited := findInheritedSpawnChild(rctx, s.tree, threadID, params.AgentID); inherited != nil {
			return NewTextErrorResponse(inheritedSpawnRefusal("message", inherited, params.AgentID)), nil
		}
		return NewTextErrorResponse(fmt.Sprintf(
			"agent_id %q is neither a sub-agent you spawned nor your own parent. "+
				"spawn_send is parent\u2194child only in v1 — messaging a sibling or unrelated agent is not supported. "+
				"Use spawn_status to see your sub-agents.", params.AgentID)), nil
	}

	target, err := s.repo.GetThread(rctx.Context, params.AgentID)
	if err != nil || target == nil {
		return NewTextErrorResponse(fmt.Sprintf("Target agent %q could not be found.", params.AgentID)), nil
	}
	// A sub-agent that stopped on an error is not finished: this message
	// resumes it. The doorbell rung below is what resumes it — the run
	// relaunches a stopped agent that has a message waiting — so without
	// one there is nothing to resume it, and it is refused like a finished
	// agent. Only a parent resumes its sub-agent; a child does not restart
	// its parent.
	resumesStoppedAgent := relationship == spawnRelationshipChild &&
		target.Status == core.ThreadStatusFailed && s.notifier != nil
	if core.ThreadStatusIsTerminal(target.Status) && !resumesStoppedAgent {
		return NewTextErrorResponse(fmt.Sprintf(
			"Agent %q has already finished (status: %s) — its loop has exited and there is nothing to deliver into. "+
				"Nothing was queued. Use spawn(agent_id=%q, ...) to resume it instead; spawn_send never silently resurrects a finished agent. "+
				"If its report says the model provider declined its last turn, do not resume it: follow that report.",
			params.AgentID, core.ThreadStatusLabel(target.Status), params.AgentID)), nil
	}

	title := params.AgentID
	if target.Title != nil && *target.Title != "" {
		title = *target.Title
	}

	msg := &core.AgentMessage{
		ID:           uuid.New().String(),
		ChatID:       rctx.ChatID,
		FromThreadID: threadID,
		ToThreadID:   params.AgentID,
		Kind:         core.AgentMessageKindMessage,
		Subject:      subject,
		Body:         params.Message,
		Status:       core.AgentMessageStatusQueued,
		CreatedAt:    time.Now(),
	}
	if err := s.mailbox.EnqueueAgentMessage(rctx.Context, msg); err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to queue message: %v", err)), nil
	}

	// Wake the recipient. Without this the row waits for the target to reach
	// an agent-loop step boundary on its own, and a parent that has fanned
	// work out to sub-agents is parked in awaitLiveDetachedSpawns and reaches
	// none — so a child reporting up to a waiting parent would not be read
	// until some OTHER child happened to finish. That is the same deadlock
	// the human send path had, and the child→parent direction is the common
	// case for it.
	if s.notifier != nil {
		s.notifier.NotifyAgentMessageQueued(rctx.Context, rctx.ChatID, params.AgentID)
	}

	if resumesStoppedAgent {
		return NewTextResponse(fmt.Sprintf(
			"Queued for delivery to %q (%s). It had stopped on an error; this message resumes it where it stopped, "+
				"and it will read it at its first turn. It has NOT been read yet — do not assume it has acted on this. "+
				"You will be notified when it finishes.",
			title, params.AgentID)), nil
	}

	return NewTextResponse(fmt.Sprintf(
		"Queued for delivery to %q (%s). It will be read at that agent's next turn. "+
			"It has NOT been read yet — do not assume it has acted on this.",
		title, params.AgentID)), nil
}

// normalizeSpawnSendSubject trims subject and checks it is one short line,
// returning the reason it is not as the tool error. A subject is refused
// rather than silently cut: a truncated subject can say something the sender
// never meant, and the model can always restate it.
func normalizeSpawnSendSubject(subject string) (string, string) {
	subject = strings.TrimSpace(subject)
	switch {
	case subject == "":
		return "", "subject is required: a one-line summary of the message (at most 100 characters)"
	case strings.ContainsAny(subject, "\r\n"):
		return "", "subject must be a single line; put the detail in message"
	case utf8.RuneCountInString(subject) > spawnSendMaxSubjectRunes:
		return "", fmt.Sprintf("subject is %d characters; keep it to at most %d and put the detail in message",
			utf8.RuneCountInString(subject), spawnSendMaxSubjectRunes)
	}
	return subject, ""
}

type spawnRelationship int

const (
	spawnRelationshipNone spawnRelationship = iota
	spawnRelationshipChild
	spawnRelationshipParent
)

// spawnSendRelationship determines whether targetThreadID is a direct spawn
// child of callerThreadID, or callerThreadID's own parent. Any other
// relationship (sibling, cousin, unrelated) is rejected — v1 is parent<->child
// only per spec.
func spawnSendRelationship(rctx *rctx.ToolContext, tree spawnChildLister, repo spawnRelationStore, callerThreadID, targetThreadID string) (spawnRelationship, error) {
	children, err := tree.ListSpawnChildren(rctx.Context, callerThreadID)
	if err != nil {
		return spawnRelationshipNone, fmt.Errorf("failed to verify agent relationship: %w", err)
	}
	for _, child := range children {
		if child.ChildThreadID != nil && *child.ChildThreadID == targetThreadID {
			return spawnRelationshipChild, nil
		}
	}

	caller, err := repo.GetThread(rctx.Context, callerThreadID)
	if err != nil || caller == nil {
		return spawnRelationshipNone, fmt.Errorf("failed to resolve calling thread: %w", err)
	}
	parentID, err := spawnParentInChat(rctx, repo, caller)
	if err != nil {
		return spawnRelationshipNone, err
	}
	if parentID != "" && parentID == targetThreadID {
		return spawnRelationshipParent, nil
	}

	return spawnRelationshipNone, nil
}

// spawnParentInChat is the thread that spawned caller, or "" when it has none.
// A branch's own thread records the thread it was branched from as its parent;
// that thread is another conversation's, not an agent of this chat.
func spawnParentInChat(rctx *rctx.ToolContext, repo spawnRelationStore, caller *core.Thread) (string, error) {
	if caller.ParentThreadID == nil || *caller.ParentThreadID == "" {
		return "", nil
	}
	parent, err := repo.GetThread(rctx.Context, *caller.ParentThreadID)
	if err != nil && !svcerr.IsNotFound(err) {
		return "", fmt.Errorf("failed to resolve parent thread: %w", err)
	}
	if err != nil || parent == nil || parent.ChatID != caller.ChatID {
		return "", nil
	}
	return parent.ID, nil
}
