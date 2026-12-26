// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// A schedule declared `timezone: owner` keeps that word in its stored config.
// It becomes a zone in two places only: converging the Temporal schedule
// (Syncer) and firing it (Firer), both through resolveSchedule, so a change of
// the owner's setting needs no rewrite of any trigger row: rescheduling their
// triggers is enough (Timezones).

// TimezoneSettingKey is the user-level setting holding a person's IANA time
// zone.
const TimezoneSettingKey = triggerspec.TimezoneSettingKey

// resolveSchedule is t's stored schedule as it runs now: in its owner's time
// zone setting when it asks for it (UTC while they have none). The setting is
// read only then. A *ConfigError is a verdict on the stored config; any other
// error is a failed read, to retry rather than run the schedule in UTC.
func resolveSchedule(ctx context.Context, settings OwnerSettings, t *core.Trigger) (*Schedule, error) {
	cfg, err := scheduleConfig(t)
	if err != nil {
		return nil, err
	}
	zone := ""
	if cfg.Timezone == triggerspec.OwnerTimezone {
		setting, err := settings.GetSetting(ctx, t.UserID, nil, TimezoneSettingKey)
		switch {
		case err == nil:
			zone = setting.Value
		case !svcerr.IsNotFound(err):
			return nil, fmt.Errorf("load the time zone of trigger %s's owner: %w", t.ID, err)
		}
	}
	return ParseScheduleConfig(cfg, zone)
}

// TimezoneClaimer writes a person's time zone when they have none.
// store.SettingExtStore satisfies it.
type TimezoneClaimer interface {
	ClaimSetting(ctx context.Context, s *core.Setting) (bool, error)
}

// TimezoneTriggers lists one person's triggers. store.TriggerExtStore
// satisfies it.
type TimezoneTriggers interface {
	ListTriggersForUser(ctx context.Context, f core.TriggerFilters) ([]*core.Trigger, error)
}

// Timezones keeps a person's schedules in their time zone.
type Timezones struct {
	settings TimezoneClaimer
	triggers TimezoneTriggers
	syncer   ProjectionSyncer
}

// NewTimezones builds a Timezones. syncer may be nil (not a nil pointer) in a
// deployment with no schedule backend: there is then nothing to reschedule.
func NewTimezones(settings TimezoneClaimer, triggers TimezoneTriggers, syncer ProjectionSyncer) *Timezones {
	return &Timezones{settings: settings, triggers: triggers, syncer: syncer}
}

// RecordTimezone saves timezone as userID's time zone when they have none, and
// then moves their `owner` schedules to it. A zone they already have is never
// replaced, and an empty or unknown one is ignored: it is what a client
// reported about itself, not an instruction.
//
// When rescheduling fails the setting stays saved and the error says so; the
// schedules converge at the next SyncAll (api-server startup), and sooner if
// the person saves the setting again (Reschedule).
func (z *Timezones) RecordTimezone(ctx context.Context, userID, timezone string) error {
	if userID == "" || !triggerspec.KnownTimezone(timezone) {
		return nil
	}
	now := time.Now().UTC()
	claimed, err := z.settings.ClaimSetting(ctx, &core.Setting{
		ID: uuid.NewString(), UserID: userID, Key: TimezoneSettingKey, Value: timezone, ValueType: "string",
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return fmt.Errorf("record the time zone of user %s: %w", userID, err)
	}
	if !claimed {
		return nil
	}
	return z.Reschedule(ctx, userID)
}

// Reschedule converges userID's enabled `owner` schedules onto their current
// setting. A paused one converges when it is resumed. One that fails does not
// stop the rest.
func (z *Timezones) Reschedule(ctx context.Context, userID string) error {
	if z.syncer == nil {
		return nil
	}
	list, err := z.triggers.ListTriggersForUser(ctx, core.TriggerFilters{UserID: userID})
	if err != nil {
		return fmt.Errorf("list the schedules of user %s: %w", userID, err)
	}
	var errs []error
	for _, t := range list {
		if t.Kind != core.TriggerKindSchedule || !t.Enabled {
			continue
		}
		// A config that does not parse has no schedule to move.
		if cfg, err := scheduleConfig(t); err != nil || cfg.Timezone != triggerspec.OwnerTimezone {
			continue
		}
		if err := z.syncer.Sync(ctx, t.ID); err != nil {
			errs = append(errs, fmt.Errorf("reschedule trigger %s: %w", t.ID, err))
		}
	}
	return errors.Join(errs...)
}
