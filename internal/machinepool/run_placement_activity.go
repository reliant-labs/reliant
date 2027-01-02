// Copyright (c) 2025 Reliant Labs
package machinepool

import (
	"context"
	"errors"
	"fmt"

	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ChatReader reads what placing a run needs about its chat.
// store.RunMachinePlacementExtStore implements it.
type ChatReader interface {
	GetRunPlacementChat(ctx context.Context, chatID string) (*core.RunPlacementChat, error)
}

// invalidPlaceRunErrorType is the non-retryable ApplicationError type of a
// request that cannot be placed however often it is asked: it names no run,
// or no pool, or its chat is gone.
const invalidPlaceRunErrorType = "InvalidRunPlacement"

// PlaceRunActivity is the PlaceRunActivityName activity: it reads the run's
// chat (owner, project, trigger placement) and places the run with Placer.
type PlaceRunActivity struct {
	Chats    ChatReader
	Projects authz.ProjectByID
	// Attached lists the chat's other projects; nil judges it by its primary.
	Attached authz.ChatAttachments
	Placer   *RunPlacer
}

// Execute places in. An unknown pool fails it with a non-retryable
// PoolNotFoundErrorType error whose message says what to do; any other
// failure is retried.
func (a PlaceRunActivity) Execute(ctx context.Context, in PlaceRunInput) (PlaceRunOutput, error) {
	chat, err := a.Chats.GetRunPlacementChat(ctx, in.ChatID)
	if errors.Is(err, core.ErrChatNotFound) {
		return PlaceRunOutput{}, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("the run's chat %s no longer exists", in.ChatID), invalidPlaceRunErrorType, err)
	}
	if err != nil {
		return PlaceRunOutput{}, err
	}
	// A chat for an end user has no machine and is never given one, so it
	// takes no member of a pool and wakes none: the run goes on with the
	// selector unpinned, and whatever needs a machine refuses. The runtime
	// keeps this answer for the whole run, so it is not given to a chat that
	// could be connected to a machine later.
	if chat.HasEndUser {
		return PlaceRunOutput{}, nil
	}
	// Nor is a chat given one when it may use a machine for none of its
	// projects (authz.ChatMayUseAMachine): no member is taken or woken, and
	// the run's own steps say why.
	primary, err := a.Projects.GetProject(ctx, chat.ProjectID)
	if err != nil {
		return PlaceRunOutput{}, fmt.Errorf("read the project of chat %s: %w", in.ChatID, err)
	}
	err = authz.ChatMayUseAMachine(ctx, &core.Chat{ID: chat.ID, UserID: chat.UserID}, primary, a.Attached, a.Projects)
	if errors.Is(err, authz.ErrChatNotProjectOwners) {
		return PlaceRunOutput{}, nil
	}
	if err != nil {
		return PlaceRunOutput{}, err
	}
	priority, err := a.Placer.runPriority(ctx, in)
	if err != nil {
		return PlaceRunOutput{}, err
	}
	disk, err := a.Placer.runDisk(ctx, in)
	if err != nil {
		return PlaceRunOutput{}, err
	}
	out, err := a.Placer.PlaceRun(ctx, RunRequest{
		PlaceRunInput: in,
		UserID:        chat.UserID,
		ProjectID:     chat.ProjectID,
		ChatPoolID:    chat.MachinePoolID,
		ChatDaemonID:  chat.ActiveDaemonID,
		Priority:      priority,
		Disk:          disk,
	})
	switch {
	case errors.Is(err, core.ErrMachinePoolNotFound):
		return PlaceRunOutput{}, temporal.NewNonRetryableApplicationError(PoolNotFoundMessage(in.Pool), PoolNotFoundErrorType, err)
	case errors.Is(err, ErrInvalidRunRequest):
		return PlaceRunOutput{}, temporal.NewNonRetryableApplicationError(err.Error(), invalidPlaceRunErrorType, err)
	}
	return out, err
}

// runPriority is a run's placement priority: the one recorded on the firing
// that launched its chat (the trigger's precedence, resolved once), else the
// one the runtime sent (the workflow's placement.priority when it is a
// literal), else 0.
func (p *RunPlacer) runPriority(ctx context.Context, in PlaceRunInput) (int, error) {
	if p.queue != nil {
		recorded, err := p.queue.GetChatPlacementPriority(ctx, in.ChatID)
		if err != nil {
			return 0, err
		}
		if recorded != nil {
			return int(*recorded), nil
		}
	}
	if in.Priority != nil {
		return int(*in.Priority), nil
	}
	return 0, nil
}

// runDisk is the disk a run asks of its member: what the firing that launched
// its chat resolved, else what the runtime sent (the workflow's placement
// sizes when they are literals), else none.
func (p *RunPlacer) runDisk(ctx context.Context, in PlaceRunInput) (DiskNeed, error) {
	if p.queue != nil {
		recorded, err := p.queue.GetChatPlacementDisk(ctx, in.ChatID)
		if err != nil {
			return DiskNeed{}, err
		}
		if recorded != nil {
			return *recorded, nil
		}
	}
	return DiskNeed{MinFreeBytes: in.MinFreeDiskBytes, PerRunBytes: in.DiskPerRunBytes}, nil
}

// PoolNotFoundMessage is what a run, or a workflow's validation, says about
// a `daemon: {pool: name}` the owner has no pool for.
func PoolNotFoundMessage(name string) string {
	return fmt.Sprintf("no machine pool named %q — create it in Settings → Machines or fix the workflow's daemon: {pool: %s}", name, name)
}
