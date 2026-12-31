// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/chatviews"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/preset"
	cfg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// LoadPresetParamsInput is defined in activities/types: this activity runs
// as a LOCAL activity (runtime.executeBookkeeping), whose input must already be
// the registered parameter type, so the workflow names it too.
type LoadPresetParamsInput = types.LoadPresetParamsInput

// LoadPresetParamsActivity loads preset params for use in spawned workflows.
// This activity exists to avoid import cycles between v2 and preset packages.
type LoadPresetParamsActivity struct {
	repo LoadPresetParamsStore
}

// NewLoadPresetParamsActivity creates a new LoadPresetParamsActivity
func NewLoadPresetParamsActivity(repo LoadPresetParamsStore) *LoadPresetParamsActivity {
	return &LoadPresetParamsActivity{repo: repo}
}

// Name returns the activity name for registration
func (a *LoadPresetParamsActivity) Name() string {
	return "LoadPresetParams"
}

// Execute loads a preset by name and returns its params: the run's project
// preset, read from the presets its machine synced (the union when it has
// never synced the project, see workflowsource.ProjectPresets), else a
// builtin. A project preset that does not parse fails the load rather than
// silently running a builtin of the same name.
func (a *LoadPresetParamsActivity) Execute(ctx context.Context, input LoadPresetParamsInput) (map[string]interface{}, error) {
	logger := activity.GetLogger(ctx)

	if input.PresetName == "" {
		return nil, fmt.Errorf("preset_name is required")
	}

	projectID, daemonID := input.ProjectID, ""
	if input.ChatID != "" && a.repo != nil {
		chat, err := chatviews.Of(a.repo).GetChat(ctx, input.ChatID)
		if err != nil {
			return nil, fmt.Errorf("load preset %s: read the run's chat: %w", input.PresetName, err)
		}
		projectID, daemonID = chat.ProjectID, launchRunMachine(chat)
	}

	// One column, not the whole config row: the row carries every indexed
	// skill and can run to tens of MB.
	if projectID != "" && a.repo != nil {
		presets, err := projectPresets(ctx, a.repo, projectID, daemonID, input.CatalogPin)
		if err != nil {
			return nil, fmt.Errorf("load preset %s: %w", input.PresetName, err)
		}
		if sp := cfg.FindStoredPresetByName(presets, input.PresetName); sp != nil {
			p, err := preset.ParsePreset([]byte(sp.YAMLContent), input.PresetName)
			if err != nil {
				return nil, fmt.Errorf("preset %s (%s): %w", input.PresetName, sp.RelativePath, err)
			}
			logger.Info("[LoadPresetParams] Loaded preset from stored config",
				"preset", input.PresetName,
				"daemon_id", daemonID,
				"param_count", len(p.Params))
			return p.InputParams(), nil
		}
	}

	// Fall back to builtin presets
	builtinPath := "presets/" + input.PresetName + ".yaml"
	data, err := builtin.BuiltinPresetsFS.ReadFile(builtinPath)
	if err == nil {
		p, err := preset.ParsePreset(data, input.PresetName)
		if err == nil {
			logger.Info("[LoadPresetParams] Loaded builtin preset",
				"preset", input.PresetName,
				"param_count", len(p.Params))
			return p.InputParams(), nil
		}
	}

	logger.Warn("[LoadPresetParams] Preset not found",
		"preset", input.PresetName,
		"project_id", input.ProjectID)
	// The user's: a workflow names a preset their project does not define (a
	// renamed or deleted preset). The run fails and says so; nobody operating
	// the server can fix it, so it is a user error, not one ERROR issue per
	// layer it passes (prod 595d7aeb, 7781d203, 23295ad3).
	return nil, svcerr.WithClass(fmt.Errorf("preset not found: %s", input.PresetName), svcerr.ClassUser)
}

// launchRunMachine is the machine a chat's runs execute on (launch.RunMachine,
// which this package cannot import): its pin, or "" for none.
func launchRunMachine(chat *db.Chat) string {
	if chat == nil || chat.NoMachine || chat.ActiveDaemonID == nil {
		return ""
	}
	return *chat.ActiveDaemonID
}
