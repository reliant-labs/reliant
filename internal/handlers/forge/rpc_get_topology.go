package forge

import (
	"context"

	"connectrpc.com/connect"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemoncmd"
)

// =============================================================================
// RPCs
// =============================================================================

// GetTopology returns the release/environment topology.
//
// It only reads (NO_SIDE_EFFECTS): the web serves it as a cached,
// refetch-on-focus GET. The project's forge name and its repos' forge apps,
// which this read used to store from the report, come from the daemon's
// config sync (ProjectConfigSnapshot.forge_project_name / forge_apps).
func (s *Service) GetTopology(
	ctx context.Context,
	req *connect.Request[reliantv1.GetForgeTopologyRequest],
) (*connect.Response[reliantv1.GetForgeTopologyResponse], error) {
	userID, err := daemoncmd.UserID(ctx)
	if err != nil {
		return nil, err
	}
	target, err := s.forgeTarget(ctx, req.Msg.ProjectId, userID)
	if err != nil {
		return nil, err
	}

	// --verify is what turns this from a local file read into a fleet of
	// cluster round trips, so it selects both the budget and whether a
	// timeout is a reachability verdict.
	verify := req.Msg.Verify
	timeout := int32(forgeTopologyTimeoutMs)
	if verify {
		timeout = forgeTopologyVerifyTimeoutMs
	}

	payload := func(projectPath string) any {
		return struct {
			ProjectPath string   `json:"project_path"`
			Verify      bool     `json:"verify,omitempty"`
			Envs        []string `json:"envs,omitempty"`
			OrgID       string   `json:"org_id,omitempty"`
			ProjectID   string   `json:"project_id,omitempty"`
		}{ProjectPath: projectPath, Verify: verify, Envs: req.Msg.Envs, OrgID: req.Msg.GetOrgId(), ProjectID: target.Project.ID}
	}

	reply, unreachable, _, err := s.forgeReadDispatch(ctx, userID, target, "forge.topology", payload, timeout, verify)
	if err != nil {
		return nil, err
	}

	return connect.NewResponse(&reliantv1.GetForgeTopologyResponse{
		Meta:       forgeMeta(reply, verify, unreachable),
		ReportJson: reply.reportJSON(),
	}), nil
}
