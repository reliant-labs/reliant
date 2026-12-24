// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// Which workflows and presets a user sees: the items hidden by default and
// the user's own overrides. The settings, preset and workflow handlers name
// these in the store role they already hold, so they ride here. Each keeps
// the guards of the repository method it replaces: an item type other than
// WORKFLOW or PRESET, or a missing user or slug, fails before any query.

// validHiddenItemType reports whether itemType is one a user can hide.
func validHiddenItemType(itemType int32) error {
	switch reliantv1.HiddenItemType(itemType) {
	case reliantv1.HiddenItemType_HIDDEN_ITEM_TYPE_WORKFLOW, reliantv1.HiddenItemType_HIDDEN_ITEM_TYPE_PRESET:
		return nil
	}
	return fmt.Errorf("item_type must be WORKFLOW (1) or PRESET (2)")
}

// ListVisibilityOverrides returns the user's overrides for an item type,
// keyed by slug.
func (r Reads) ListVisibilityOverrides(ctx context.Context, userID string, itemType int32) (map[string]bool, error) {
	if r.visibility == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" {
		return nil, fmt.Errorf("user_id cannot be empty")
	}
	if err := validHiddenItemType(itemType); err != nil {
		return nil, err
	}
	return r.visibility.ListVisibilityOverrides(ctx, userID, reliantv1.HiddenItemType(itemType))
}

// SetVisibilityOverride records the user's visibility preference for an item.
func (r Reads) SetVisibilityOverride(ctx context.Context, userID string, itemType int32, slug string, isVisible bool) error {
	if r.visibility == nil {
		return ErrNoDatabase
	}
	if userID == "" {
		return fmt.Errorf("user_id cannot be empty")
	}
	if err := validHiddenItemType(itemType); err != nil {
		return err
	}
	if slug == "" {
		return fmt.Errorf("slug cannot be empty")
	}
	return r.visibility.SetVisibilityOverride(ctx, userID, reliantv1.HiddenItemType(itemType), slug, isVisible)
}

// ListHiddenItemDefaults returns the slugs of the items hidden by default.
func (r Reads) ListHiddenItemDefaults(ctx context.Context, itemType int32) ([]string, error) {
	if r.itemDefaults == nil {
		return nil, ErrNoDatabase
	}
	if err := validHiddenItemType(itemType); err != nil {
		return nil, err
	}
	return r.itemDefaults.ListHiddenItemDefaults(ctx, itemType)
}
