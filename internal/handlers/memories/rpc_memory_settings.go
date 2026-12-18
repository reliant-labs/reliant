package memories

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

var modes = map[pb.MemoryMode]memory.Mode{
	pb.MemoryMode_MEMORY_MODE_ON:       memory.ModeOn,
	pb.MemoryMode_MEMORY_MODE_OFF:      memory.ModeOff,
	pb.MemoryMode_MEMORY_MODE_NO_LEARN: memory.ModeNoLearn,
}

func toSettings(st memory.UserSettings) *pb.MemorySettings {
	return &pb.MemorySettings{Mode: to(modes, st.Mode), ReviewEnabled: st.ReviewEnabled,
		ReviewWeekday: int32(st.ReviewWeekday), ReviewUnusedDays: int32(st.UnusedDays), ReviewMaxItems: int32(st.MaxItems)}
}

func toOrgSettings(st *memory.OrgSettings) *pb.OrgMemorySettings {
	return &pb.OrgMemorySettings{OrgId: st.OrgID, ShareLearnedFacts: st.ShareLearnedFacts, UpdatedBy: st.UpdatedBy,
		UpdatedAt: stamp(st.UpdatedAt), CanEdit: st.CanEdit}
}

// GetMemorySettings is the caller's own switches (memory.Service.GetSettings).
func (s *Service) GetMemorySettings(
	ctx context.Context,
	_ *connect.Request[pb.GetMemorySettingsRequest],
) (*connect.Response[pb.GetMemorySettingsResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.deps.Memory.GetSettings(ctx, c.userID)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetMemorySettingsResponse{Settings: toSettings(st)}), nil
}

// UpdateMemorySettings changes the caller's own switches
// (memory.Service.UpdateSettings): a person's choice, so software's
// credential is refused.
func (s *Service) UpdateMemorySettings(
	ctx context.Context,
	req *connect.Request[pb.UpdateMemorySettingsRequest],
) (*connect.Response[pb.UpdateMemorySettingsResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := requirePerson(ctx, "change memory settings"); err != nil {
		return nil, err
	}
	m := req.Msg
	var u memory.SettingsUpdate
	if m.Mode != nil {
		mode, err := from(modes, m.GetMode(), "mode")
		if err != nil {
			return nil, err
		}
		if mode == "" {
			return nil, svcerr.InvalidArgument("mode is on, off or no_learn")
		}
		u.Mode = &mode
	}
	u.ReviewEnabled = m.ReviewEnabled
	if m.ReviewWeekday != nil {
		d := time.Weekday(m.GetReviewWeekday())
		u.ReviewWeekday = &d
	}
	if m.ReviewUnusedDays != nil {
		n := int(m.GetReviewUnusedDays())
		u.UnusedDays = &n
	}
	if m.ReviewMaxItems != nil {
		n := int(m.GetReviewMaxItems())
		u.MaxItems = &n
	}
	st, err := s.deps.Memory.UpdateSettings(ctx, c.userID, u)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.UpdateMemorySettingsResponse{Settings: toSettings(st)}), nil
}

// GetOrgMemorySettings is an org's memory settings, for its live members
// (memory.Service.GetOrgSettings).
func (s *Service) GetOrgMemorySettings(
	ctx context.Context,
	req *connect.Request[pb.GetOrgMemorySettingsRequest],
) (*connect.Response[pb.GetOrgMemorySettingsResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetOrgId() == "" {
		return nil, svcerr.InvalidArgument("org_id is required")
	}
	st, err := s.deps.Memory.GetOrgSettings(ctx, c.userID, req.Msg.GetOrgId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetOrgMemorySettingsResponse{Settings: toOrgSettings(st)}), nil
}

// UpdateOrgMemorySettings changes an org's memory settings
// (memory.Service.UpdateOrgSettings): an owner or admin of the org, as a
// person.
func (s *Service) UpdateOrgMemorySettings(
	ctx context.Context,
	req *connect.Request[pb.UpdateOrgMemorySettingsRequest],
) (*connect.Response[pb.UpdateOrgMemorySettingsResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := requirePerson(ctx, "change an organization's memory settings"); err != nil {
		return nil, err
	}
	if req.Msg.GetOrgId() == "" {
		return nil, svcerr.InvalidArgument("org_id is required")
	}
	st, err := s.deps.Memory.UpdateOrgSettings(ctx, c.userID, req.Msg.GetOrgId(), req.Msg.GetShareLearnedFacts())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.UpdateOrgMemorySettingsResponse{Settings: toOrgSettings(st)}), nil
}
