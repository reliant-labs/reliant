// Copyright (c) 2025 Reliant Labs
package settings

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/orgfunding"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// ============================================================================
// Helper Methods
// ============================================================================

// settingToProto converts a db.Setting to proto Setting
func settingToProto(s *db.Setting) *reliantv1.Setting {
	setting := &reliantv1.Setting{
		Id:        s.ID,
		Key:       s.Key,
		Value:     s.Value,
		ValueType: s.ValueType,
		CreatedAt: s.CreatedAt.Format(time.RFC3339),
		UpdatedAt: s.UpdatedAt.Format(time.RFC3339),
	}
	if s.ProjectID != nil {
		setting.ProjectId = s.ProjectID
	}
	return setting
}

// validateSettingValue refuses a value the server would misread for a key it
// interprets. Settings are otherwise free-form.
func validateSettingValue(key, value string) error {
	if key == automationpolicy.ApprovalSettingKey {
		switch automationpolicy.ApprovalMode(value) {
		case automationpolicy.ApprovalAlways, automationpolicy.ApprovalOnCapabilityChange, automationpolicy.ApprovalNever, automationpolicy.ApprovalSkipAll:
		default:
			return svcerr.InvalidArgument(fmt.Sprintf("%s must be always, on_capability_change, never or skip_all", key))
		}
	}
	if key == triggerspec.TimezoneSettingKey && !triggerspec.KnownTimezone(value) {
		return svcerr.InvalidArgument(fmt.Sprintf("%s must be an IANA time zone name, such as America/New_York", key))
	}
	return nil
}

// applyTimezone moves the person's `timezone: owner` schedules after a write of
// key: their user-level time zone is what those run in. It runs after the row
// is committed, so a failure says the setting is saved. The schedules then
// converge at the next startup sync, and saving the setting again retries now.
func (s *Service) applyTimezone(ctx context.Context, userID string, projectID *string, key string) error {
	if key != triggerspec.TimezoneSettingKey || projectID != nil {
		return nil
	}
	if err := s.deps.Timezones.Reschedule(ctx, userID); err != nil {
		logging.WarnContext(ctx, "could not reschedule after a time zone change", "user_id", userID, "error", err)
		return svcerr.Unavailable("your time zone is saved, but some automations have not moved to it yet: save it again to retry")
	}
	return nil
}

// guardSettingWrite refuses a write of a setting only a person may change. The
// person's org funding choice (orgfunding.SettingKey) says whether a chat in an
// org may spend their own AI accounts: it is the same consent as answering the
// chat's question (ProviderAccountService.ResolvePersonalFundingChoice), so an
// agent's or a script's credential may not set it, nor clear it, on any path.
// The approvals setting decides what agents do without asking, so the
// credential a machine's runs hold may not write it either.
func guardSettingWrite(ctx context.Context, key string) error {
	switch key {
	case orgfunding.SettingKey:
		return orgs.RequirePerson(ctx, "change who pays for your AI in an organization")
	case automationpolicy.ApprovalSettingKey:
		return auth.RequireNotMachineBound(ctx, "change when agents need your approval")
	}
	return nil
}

// upsertSetting creates or updates a setting
func (s *Service) upsertSetting(ctx context.Context, userID string, projectID *string, key, value string) error {
	setting, err := s.deps.Repo.GetSetting(ctx, userID, projectID, key)
	if err != nil {
		// The store says "unset" as its NotFound; anything else is a failure.
		if !svcerr.IsNotFound(err) {
			return err
		}

		// Setting doesn't exist, create it
		newSetting := &db.Setting{
			ID:        uuid.New().String(),
			UserID:    userID,
			ProjectID: projectID,
			Key:       key,
			Value:     value,
			ValueType: "string",
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}
		return s.deps.Repo.CreateSetting(ctx, newSetting)
	}

	// Setting exists, update it
	setting.Value = value
	setting.UpdatedAt = time.Now().UTC()
	return s.deps.Repo.UpdateSetting(ctx, setting)
}
