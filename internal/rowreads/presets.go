// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The preset rows. Launch, chat, triggers and the preset service all resolve
// a preset by slug through their store role, so the preset reads ride with
// the by-id reads; the preset service's writes ride with them, on the ctx
// they are given, as the repository methods they replace did.

// GetPresetBySlug returns the user's global preset with that slug.
func (r Reads) GetPresetBySlug(ctx context.Context, userID, slug string) (*core.Preset, error) {
	if r.presets == nil {
		return nil, ErrNoDatabase
	}
	return r.presets.GetPresetBySlug(ctx, userID, slug)
}

// GetPresetBySlugAndProject returns the user's preset with that slug scoped
// to the project.
func (r Reads) GetPresetBySlugAndProject(ctx context.Context, userID, slug, projectID string) (*core.Preset, error) {
	if r.presets == nil {
		return nil, ErrNoDatabase
	}
	return r.presets.GetPresetBySlugAndProject(ctx, userID, slug, projectID)
}

// ListPresetsByTag lists the presets visible in the project (the user's
// global ones and the project's own) that carry tag.
func (r Reads) ListPresetsByTag(ctx context.Context, userID, tag, projectID string) ([]*core.Preset, error) {
	if r.presets == nil {
		return nil, ErrNoDatabase
	}
	return r.presets.ListPresetsByTag(ctx, userID, tag, projectID)
}

// ListUserPresetsByProject lists the user's global presets and the project's
// own.
func (r Reads) ListUserPresetsByProject(ctx context.Context, userID, projectID string) ([]*core.Preset, error) {
	if r.presets == nil {
		return nil, ErrNoDatabase
	}
	return r.presets.ListUserPresetsByProject(ctx, userID, projectID)
}

// CreatePreset inserts a preset and returns it as stored.
func (r Reads) CreatePreset(ctx context.Context, preset *core.Preset) (*core.Preset, error) {
	if r.presets == nil {
		return nil, ErrNoDatabase
	}
	return r.presets.InsertPreset(ctx, preset)
}

// UpdatePreset replaces a preset and returns it as stored.
func (r Reads) UpdatePreset(ctx context.Context, preset *core.Preset) (*core.Preset, error) {
	if r.presets == nil {
		return nil, ErrNoDatabase
	}
	return r.presets.ReplacePreset(ctx, preset)
}

// DeletePreset deletes a preset.
func (r Reads) DeletePreset(ctx context.Context, id string) error {
	if r.presets == nil {
		return ErrNoDatabase
	}
	return r.presets.RemovePreset(ctx, id)
}
