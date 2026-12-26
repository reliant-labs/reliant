package streaming

import (
	"context"
	"encoding/json"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// A member at reply or manage follows the run they write to: its activity,
// which is a user-level update of the chat's OWNER (chatactivity), so the
// member's chat stream forwards it (control-plane
// docs/design/chat-collaboration.md §11.1). Only with collaboration on, only
// about this chat, and only the fields memberActivity lists: the frame is
// built from them, never by passing the owner's update on, so a field added
// to that update later does not reach members. The owner's update also names
// their user, their per-user sequence, the chat's project, their worktree and
// the org; none of those is sent. A viewer at view, and everyone with
// collaboration off, gets none of this, as before.

// memberActivity is the whole of what a member's activity frame carries, in
// the data_json of a CHAT_ACTIVITY_CHANGED user update.
type memberActivity struct {
	ChatID         string `json:"chat_id"`
	Activity       int32  `json:"activity"`
	WorkingThreads int32  `json:"working_threads"`
}

// followsActivityAsMember reports whether a chat stream opened at access
// forwards the chat's activity to its reader: a member, not the owner (whose
// own user stream carries it), at reply or manage, with collaboration on.
func (s *Service) followsActivityAsMember(access authz.Access) bool {
	return access.Viewer() && access.AtLeast(authz.AccessReply) && s.deps.Collaboration.GetEnabled()
}

// memberActivityEvent is the frame a member's stream sends for chatID's
// activity: a CHAT_ACTIVITY_CHANGED user update naming the chat and nothing
// else. sequence_number is 0: the owner's per-user sequence is theirs, and a
// client applies an update without one in the order it arrives.
func memberActivityEvent(chatID string, a memberActivity) *reliantv1.ChatStreamEvent {
	a.ChatID = chatID
	data, err := json.Marshal(a)
	if err != nil {
		data = []byte("{}")
	}
	id := chatID
	return &reliantv1.ChatStreamEvent{
		Event: &reliantv1.ChatStreamEvent_UserUpdates{
			UserUpdates: &reliantv1.ChatUserUpdates{
				Updates: []*reliantv1.UserUpdateData{{
					UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED,
					EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT,
					EntityId:   chatID,
					ChatId:     &id,
					DataJson:   string(data),
				}},
			},
		},
	}
}

// memberActivityFrame is the member's frame for u, one of the owner's user
// updates, when u is this chat's activity; false for anything else (another
// chat of theirs, any other kind of update, a payload that names no
// activity).
func memberActivityFrame(chatID string, u *db.UserUpdate) (*reliantv1.ChatStreamEvent, bool) {
	if u == nil || u.UpdateType != reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED ||
		u.ChatID == nil || *u.ChatID != chatID {
		return nil, false
	}
	var in struct {
		Activity       *int32 `json:"activity"`
		WorkingThreads int32  `json:"working_threads"`
	}
	if err := json.Unmarshal(u.Data, &in); err != nil || in.Activity == nil {
		return nil, false
	}
	return memberActivityEvent(chatID, memberActivity{Activity: *in.Activity, WorkingThreads: in.WorkingThreads}), true
}

// sendMemberActivityNow sends chatID's activity as it is now, so a member who
// opens or reopens the chat mid-run (or mid-wait) starts from the right state
// rather than from the next change. A failed read is logged and skipped: the
// next change still reaches them.
func (s *Service) sendMemberActivityNow(ctx context.Context, chatID string, out chatSender) error {
	if s.deps.ChatActivity == nil {
		return nil
	}
	state, err := s.deps.ChatActivity.GetChatActivityState(ctx, chatID)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_STREAM_CHAT+" Could not read the chat's activity for a member's stream",
			"chatID", shortID(chatID), "error", err)
		return nil
	}
	return out.Send(memberActivityEvent(chatID, memberActivity{Activity: int32(state.Activity), WorkingThreads: int32(state.WorkingThreads)}))
}
