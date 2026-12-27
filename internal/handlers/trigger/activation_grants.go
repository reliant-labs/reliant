// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"fmt"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
)

// A trigger's runs wake its machine with a token that is minted and revoked
// with the owner's session. A run held to its own session may have none, so an
// activation change that needs either is refused before anything is written:
// applied without it, the trigger would look enabled and never wake its
// machine, or leave a live token behind. Pausing is the exception
// (pauseNotice): it must always work.

// refuseBeyondSession refuses the change that makes existing (nil on create)
// into def when it needs a wake token minted or revoked and ctx's run cannot.
func (s *Service) refuseBeyondSession(ctx context.Context, user string, existing *core.Trigger, def *pb.TriggerDefinition) error {
	if !s.grants.beyondSession(ctx, user) {
		return nil
	}
	enabled := def.Enabled == nil || *def.Enabled
	if enabled {
		machines := []string{def.GetDaemonId()}
		if def.GetMachinePoolId() != "" {
			pool, err := s.ownAgentPool(ctx, user, def.GetMachinePoolId())
			if err != nil {
				return err
			}
			machines = nil
			for _, m := range pool.Members {
				machines = append(machines, m.DaemonID)
			}
		}
		for _, id := range machines {
			if id == "" || !s.grants.wakes(ctx, id) {
				continue
			}
			held, err := s.grants.held(ctx, user, id)
			if err != nil {
				return tools.RefuseActivation("the machine's wake token could not be read; try again", err)
			}
			if !held {
				return refusedPrecondition(fmt.Sprintf("machine %s has no wake token yet, and creating one needs its owner's sign-in, which this unattended run does not have. Nothing was changed. The owner can make this change in the app or in a chat of their own", s.machineLabel(ctx, id)))
			}
		}
	}
	// The same cases UpdateTrigger releases the old machine's token in. A
	// paused trigger was not using it.
	if existing == nil || !existing.Enabled || (enabled && def.GetDaemonId() == existing.DaemonID) || !s.grants.wakes(ctx, existing.DaemonID) {
		return nil
	}
	if enabled && def.GetMachinePoolId() != "" {
		// An enabled pool trigger keeps every token (automationGrants.used).
		return nil
	}
	left, err := s.leavesToken(ctx, user, existing.DaemonID, existing.ID)
	if err != nil {
		return tools.RefuseActivation("the machine's wake token could not be checked; try again", err)
	}
	if left {
		return refusedPrecondition(fmt.Sprintf("this change ends the use of the wake token of machine %s, and revoking it needs its owner's sign-in, which this unattended run does not have. Nothing was changed. The owner can make this change in the app or in a chat of their own; pause_trigger works from here", s.machineLabel(ctx, existing.DaemonID)))
	}
	return nil
}

// leavesToken reports whether a wake token is held for daemonID that no
// enabled trigger but except uses.
func (s *Service) leavesToken(ctx context.Context, user, daemonID, except string) (bool, error) {
	held, err := s.grants.held(ctx, user, daemonID)
	if err != nil || !held {
		return false, err
	}
	used, err := s.grants.used(ctx, user, daemonID, except)
	return !used, err
}

// pauseNotice is what a pause by ctx's run tells about the wake token it
// cannot revoke, "" when it leaves none. A failed check never stops the pause;
// it reads as a token left.
func (s *Service) pauseNotice(ctx context.Context, user string, existing *core.Trigger) string {
	if existing.DaemonID == "" || !s.grants.beyondSession(ctx, user) {
		return ""
	}
	left, err := s.leavesToken(ctx, user, existing.DaemonID, existing.ID)
	if err != nil {
		logging.WarnContext(ctx, "could not check the wake token of a paused trigger's machine",
			"trigger_id", existing.ID, "daemon_id", existing.DaemonID, "error", err)
	} else if !left {
		return ""
	}
	return fmt.Sprintf("The wake token of machine %s may still be valid: revoking it needs the owner's sign-in, which this unattended run does not have. The owner can revoke it in Settings > Access tokens, where its name starts with reliant-automation", s.machineLabel(ctx, existing.DaemonID))
}

// machineLabel names a machine to its owner.
func (s *Service) machineLabel(ctx context.Context, id string) string {
	if d, err := s.deps.Repo.GetDaemon(ctx, id); err == nil && d != nil && d.Name != "" {
		return fmt.Sprintf("%s (id %s)", d.Name, id)
	}
	return "id " + id
}
