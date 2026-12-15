package connections

import (
	"context"
	"errors"
	"strings"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// launchEvents reads the event that launched a chat. Owners satisfies it.
type launchEvents interface {
	GetTriggerEventByChatID(ctx context.Context, chatID string) (*core.TriggerEvent, error)
}

// ActivationRepositoryParam is the activation input that binds an activation
// with no repository event (a schedule, a manual fire) to one repository,
// "owner/name".
const ActivationRepositoryParam = "repository"

// ActivationRepositoryOf returns the repository ("owner/name") the activation
// that launched runID's chat is bound to, or "" when the chat was not launched
// by an activation or the activation names no repository. It is what a
// server-side repository content write is scoped to (httpaction's
// repoContentWrites; owner decision c669496f, 2026-12-15: workflows only,
// on the activation's repository):
//
//   - the repository of the GitHub event that fired the activation (the
//     event's `repository` attribute), when it fired for one;
//   - else the activation's own `repository` input (ActivationRepositoryParam),
//     as stored on the activation: the repository its owner configured, never
//     a value the run computed.
//
// The run is read as OwnerOf reads it: a workflow id, else a thread id.
func (r *Resolver) ActivationRepositoryOf(ctx context.Context, runID string) (string, error) {
	chatID, err := r.chatOf(ctx, runID)
	if err != nil || chatID == "" {
		return "", err
	}
	events, ok := r.owners.(launchEvents)
	if !ok {
		return "", nil
	}
	ev, err := events.GetTriggerEventByChatID(ctx, chatID)
	if errors.Is(err, core.ErrTriggerEventNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if ev == nil {
		return "", nil
	}
	if repo := eventRepository(ev.Payload); repo != "" {
		return repo, nil
	}
	if ev.TriggerID == nil || *ev.TriggerID == "" {
		return "", nil
	}
	trigger, err := r.owners.GetTrigger(ctx, *ev.TriggerID)
	if errors.Is(err, core.ErrTriggerNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if trigger == nil {
		return "", nil
	}
	repo, _ := trigger.Params[ActivationRepositoryParam].(string)
	return strings.TrimSpace(repo), nil
}

// eventRepository is the repository a GitHub integration event fired for: its
// `repository` attribute (internal/integrations/webhook's payload shape).
func eventRepository(payload map[string]any) string {
	if integration, _ := payload["integration"].(string); integration != "github" {
		return ""
	}
	attrs, _ := payload["attributes"].(map[string]any)
	repo, _ := attrs["repository"].(string)
	return strings.TrimSpace(repo)
}

// chatOf is the chat runID belongs to, read as actorOf reads the run: its
// workflow row, else its thread (through the thread's workflow, then the
// thread's own chat).
func (r *Resolver) chatOf(ctx context.Context, runID string) (string, error) {
	if runID == "" {
		return "", newError(CodeFailedPrecondition, "no run to resolve a connection for")
	}
	if run, err := r.runs.LoadWorkflow(ctx, runID); err == nil && run != nil {
		return run.ChatID, nil
	}
	if thread, err := r.owners.GetThread(ctx, runID); err == nil && thread != nil {
		if thread.WorkflowID != nil && *thread.WorkflowID != "" {
			if run, werr := r.runs.LoadWorkflow(ctx, *thread.WorkflowID); werr == nil && run != nil && run.ChatID != "" {
				return run.ChatID, nil
			}
		}
		return thread.ChatID, nil
	}
	return "", newError(CodeFailedPrecondition, "run %q not found", runID)
}
