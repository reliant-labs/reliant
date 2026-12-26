// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// ownScheduleFor is the schedule of its own an activation holds after def is
// written over existing (nil on create): def's, none when def clears it, else
// what it had. Only an activation of a declared schedule trigger can have one.
func ownScheduleFor(def *reliantv1.TriggerDefinition, existing *core.Trigger, decl *triggers.Declaration) (*core.OwnSchedule, error) {
	asked := def.OwnSchedule != nil || def.ClearOwnSchedule
	if decl == nil || decl.Source.Kind != core.TriggerKindSchedule {
		if asked {
			return nil, refused("own_schedule and clear_own_schedule apply only to an activation of a workflow's declared schedule trigger")
		}
		return nil, nil
	}
	switch {
	case def.OwnSchedule != nil && def.ClearOwnSchedule:
		return nil, refused("own_schedule and clear_own_schedule are mutually exclusive: set a schedule, or clear it")
	case def.ClearOwnSchedule:
		return nil, nil
	case def.OwnSchedule == nil:
		if existing == nil {
			return nil, nil
		}
		return existing.OwnSchedule, nil
	}
	var declared core.ScheduleConfig
	if err := json.Unmarshal(decl.Source.Config, &declared); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("could not read the declared schedule"))
	}
	own := core.OwnSchedule{Cron: def.OwnSchedule.Cron, Interval: def.OwnSchedule.GetInterval(), Timezone: def.OwnSchedule.Timezone}
	// A zone left unsaid is the one it runs in now: changing only the time
	// must not move it to another one.
	if own.Timezone == "" && existing != nil && existing.OwnSchedule != nil {
		own.Timezone = existing.OwnSchedule.Timezone
	}
	if own.Timezone == "" {
		own.Timezone = declared.Timezone
	}
	if own.Timezone == "" {
		own.Timezone = "UTC"
	}
	// The rules of a declared schedule, on the schedule as it will run.
	if err := triggerspec.ValidateSchedule(own.Over(declared)); err != nil {
		return nil, refused(err.Error())
	}
	return &own, nil
}

// freeRunsPerWeek is how often an activation may be made to run by changing
// its schedule without the change widening its power: once a day. Every run is
// a whole agent run on the owner's billing, so moving its time or choosing its
// days asks for nothing, and making it run more often than it does now and
// more than daily is new spending, which needs a card under
// on_capability_change. It is an absolute line, not a ratio, so a chain of
// small increases cannot climb past it unasked.
const freeRunsPerWeek = 7

// frequencyCapability is the power a change of existing's own schedule into
// row's adds by making it run more often, or "" when it adds none: the
// schedule of its own did not change, it runs no more often than before, or at
// most daily. A schedule the workflow's author changed is not this change's.
func frequencyCapability(existing, row *core.Trigger) string {
	if row.Kind != core.TriggerKindSchedule || reflect.DeepEqual(existing.OwnSchedule, row.OwnSchedule) {
		return ""
	}
	after, err := peakRuns(row)
	if err != nil {
		return "frequency:unknown"
	}
	if after <= freeRunsPerWeek {
		return ""
	}
	// An unreadable schedule before is treated as never running, so the
	// change asks.
	before, err := peakRuns(existing)
	if err == nil && after <= before {
		return ""
	}
	return fmt.Sprintf("frequency:up to %d runs a week", after)
}

func peakRuns(t *core.Trigger) (int, error) {
	cfg, err := t.ScheduleConfig()
	if err != nil {
		return 0, err
	}
	return triggerspec.PeakRunsPerWeek(cfg)
}

// effectiveSourceConfig is row's source config as a card discloses it: an
// activation's own schedule stands in place of the declared one.
func effectiveSourceConfig(row *core.Trigger) (map[string]any, error) {
	var config map[string]any
	if err := json.Unmarshal(row.Config, &config); err != nil {
		return nil, fmt.Errorf("trigger %s config: %w", row.ID, err)
	}
	if row.OwnSchedule == nil {
		return config, nil
	}
	raw, err := json.Marshal(row.OwnSchedule)
	if err != nil {
		return nil, fmt.Errorf("trigger %s own schedule: %w", row.ID, err)
	}
	for _, key := range []string{"cron", "interval", "timezone", "owner_timezone"} {
		delete(config, key)
	}
	// Decoded over the map: only the keys the own schedule sets.
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, fmt.Errorf("trigger %s own schedule: %w", row.ID, err)
	}
	return config, nil
}
