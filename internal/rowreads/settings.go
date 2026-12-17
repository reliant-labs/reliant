// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The setting rows. Every area that honours a user's preference (funding,
// account routing, model and tool preferences, the worktree sweep) names
// these in its store role, so they ride with the by-id reads rather than in a
// role of their own. The writes run on the ctx they are given, so a setting
// written inside a RunTx joins that transaction. Each keeps the guards of the
// repository method it replaces: a missing user, key or id fails before any
// query.

// GetSetting reads the setting of one scope (user-level when projectID is
// nil); a missing one is svcerr.NotFound.
func (r Reads) GetSetting(ctx context.Context, userID string, projectID *string, key string) (*core.Setting, error) {
	if r.settings == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user_id cannot be empty")
	}
	if key == "" {
		return nil, fmt.Errorf("setting key cannot be empty")
	}
	return r.settings.GetSetting(ctx, userID, projectID, key)
}

// GetSettingValue returns a user-level setting's value, and whether it is
// set. Any failure to read it counts as unset.
func (r Reads) GetSettingValue(ctx context.Context, userID, key string) (string, bool) {
	setting, err := r.GetSetting(ctx, userID, nil, key)
	if err != nil || setting == nil {
		return "", false
	}
	return setting.Value, true
}

// ListSettings returns every setting of one scope, by key.
func (r Reads) ListSettings(ctx context.Context, userID string, projectID *string) ([]*core.Setting, error) {
	if r.settings == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user_id cannot be empty")
	}
	return r.settings.ListSettings(ctx, userID, projectID)
}

// ListSettingsByKey returns the user's settings, every scope, whose key is
// LIKE keyPattern, by key.
func (r Reads) ListSettingsByKey(ctx context.Context, userID string, keyPattern string) ([]*core.Setting, error) {
	if r.settings == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user_id cannot be empty")
	}
	if keyPattern == "" {
		return nil, fmt.Errorf("key pattern cannot be empty")
	}
	return r.settings.ListSettingsByKey(ctx, userID, keyPattern)
}

// CreateSetting writes a setting, replacing the value of an existing one with
// the same user, project and key (store.UpsertSetting).
func (r Reads) CreateSetting(ctx context.Context, setting *core.Setting) error {
	if r.settings == nil {
		return ErrNoDatabase
	}
	if setting == nil {
		return fmt.Errorf("setting cannot be nil")
	}
	if setting.ID == "" {
		return fmt.Errorf("setting ID cannot be empty")
	}
	if setting.UserID == "" {
		return fmt.Errorf("setting user_id cannot be empty")
	}
	if setting.Key == "" {
		return fmt.Errorf("setting key cannot be empty")
	}
	return r.settings.UpsertSetting(ctx, setting)
}

// UpdateSetting rewrites the setting's value and value type; a missing one is
// not an error (store.ReplaceSettingValue).
func (r Reads) UpdateSetting(ctx context.Context, setting *core.Setting) error {
	if r.settings == nil {
		return ErrNoDatabase
	}
	if setting == nil {
		return fmt.Errorf("setting cannot be nil")
	}
	if setting.ID == "" {
		return fmt.Errorf("setting ID cannot be empty")
	}
	return r.settings.ReplaceSettingValue(ctx, setting)
}

// DeleteSetting deletes the setting; a missing one is not an error.
func (r Reads) DeleteSetting(ctx context.Context, id string) error {
	if r.settings == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("setting ID cannot be empty")
	}
	return r.settings.RemoveSetting(ctx, id)
}

// SetString writes a user's string setting of one scope (user-level when
// projectID is nil): the existing row's value is replaced, else a row is
// created.
func (r Reads) SetString(ctx context.Context, userID string, projectID *string, key, value string) error {
	if r.settings == nil {
		return ErrNoDatabase
	}
	if userID == "" {
		return fmt.Errorf("user_id cannot be empty")
	}
	if key == "" {
		return fmt.Errorf("setting key cannot be empty")
	}
	const valueType = "string"
	setting, err := r.settings.GetSetting(ctx, userID, projectID, key)
	if err != nil {
		if !svcerr.IsNotFound(err) {
			return err
		}
		now := time.Now()
		return r.settings.UpsertSetting(ctx, &core.Setting{
			ID:        uuid.New().String(),
			UserID:    userID,
			ProjectID: projectID,
			Key:       key,
			Value:     value,
			ValueType: valueType,
			CreatedAt: now,
			UpdatedAt: now,
		})
	}
	setting.Value = value
	setting.ValueType = valueType
	return r.settings.ReplaceSettingValue(ctx, setting)
}
