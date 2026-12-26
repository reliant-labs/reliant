package wait

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

// waitToProto is a stored wait as the rpcs answer it. forViewer shapes it
// for someone who reads the chat without owning it (authz.Access.Viewer):
// the conditions, their met ticks, the deadline and the outcome, which the
// transcript already shows, without what only the owner acts on: the
// evidence and errors of each check, why checking is impaired (a GitHub
// account of the owner's to reconnect), and why the wait failed (the error
// of its last check). A cancel's reason is someone's own words, so it stays.
func waitToProto(w *core.Wait, forViewer bool) (*pb.Wait, error) {
	leaves, err := conditions.UnmarshalConditions(w.Conditions)
	if err != nil {
		return nil, fmt.Errorf("wait %s: %w", w.ID, err)
	}
	states, err := conditions.UnmarshalStates(w.LeafState, len(leaves))
	if err != nil {
		return nil, fmt.Errorf("wait %s: %w", w.ID, err)
	}
	out := &pb.Wait{
		Id:                 w.ID,
		ChatId:             w.ChatID,
		ThreadId:           w.ThreadID,
		ToolCallId:         w.ToolCallID,
		UserId:             w.UserID,
		OrgId:              w.OrgID,
		Title:              w.Title,
		Mode:               modeToProto(w.Mode),
		Conditions:         leaves,
		LeafStatus:         make([]*pb.WaitLeafStatus, len(states)),
		ResumeNote:         w.ResumeNote,
		Deadline:           timestamppb.New(w.Deadline),
		State:              stateToProto(w.State),
		Outcome:            outcomeToProto(w.Outcome),
		NextCheckAt:        timeToProto(w.NextCheckAt),
		CheckCount:         int32(min(w.CheckCount, 1<<31-1)), //nolint:gosec // clamped to int32
		LastCheckedAt:      timeToProto(w.LastCheckedAt),
		LastError:          w.LastError,
		Degraded:           w.Degraded,
		CreatedAt:          timestamppb.New(w.CreatedAt),
		ResolvedAt:         timeToProto(w.ResolvedAt),
		DeliveredAt:        timeToProto(w.DeliveredAt),
		DeliveredMessageId: w.DeliveredMessageID,
	}
	for i, st := range states {
		leaf := &pb.WaitLeafStatus{Index: int32(i), Met: st.Met} //nolint:gosec // at most MaxConditions leaves
		if !st.CheckedAt.IsZero() {
			leaf.CheckedAt = timestamppb.New(st.CheckedAt)
		}
		if !forViewer {
			leaf.Evidence = st.Evidence
			leaf.LastError = st.LastError
		}
		out.LeafStatus[i] = leaf
	}
	var detail struct {
		By     string `json:"by"`
		Reason string `json:"reason"`
	}
	if len(w.OutcomeDetail) > 0 {
		// A detail that is not an object (a newer release's) leaves both
		// empty; the outcome itself still reads.
		_ = json.Unmarshal(w.OutcomeDetail, &detail)
	}
	out.OutcomeReason = detail.Reason
	if w.State == core.WaitCancelled {
		out.CancelledBy = detail.By
	}
	if forViewer {
		out.LastError = ""
		out.Degraded = ""
		if w.Outcome == core.WaitOutcomeFailed {
			out.OutcomeReason = ""
		}
	}
	return out, nil
}

func timeToProto(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func modeToProto(m core.WaitMode) pb.WaitMode {
	switch m {
	case core.WaitModeAny:
		return pb.WaitMode_WAIT_MODE_ANY
	case core.WaitModeAll:
		return pb.WaitMode_WAIT_MODE_ALL
	}
	return pb.WaitMode_WAIT_MODE_UNSPECIFIED
}

func stateToProto(s core.WaitState) pb.WaitState {
	switch s {
	case core.WaitOpen:
		return pb.WaitState_WAIT_STATE_OPEN
	case core.WaitResolved:
		return pb.WaitState_WAIT_STATE_RESOLVED
	case core.WaitDelivered:
		return pb.WaitState_WAIT_STATE_DELIVERED
	case core.WaitCancelled:
		return pb.WaitState_WAIT_STATE_CANCELLED
	}
	return pb.WaitState_WAIT_STATE_UNSPECIFIED
}

// stateFromProto is a requested state as stored; false for UNSPECIFIED or
// a state this release does not know.
func stateFromProto(s pb.WaitState) (core.WaitState, bool) {
	switch s {
	case pb.WaitState_WAIT_STATE_OPEN:
		return core.WaitOpen, true
	case pb.WaitState_WAIT_STATE_RESOLVED:
		return core.WaitResolved, true
	case pb.WaitState_WAIT_STATE_DELIVERED:
		return core.WaitDelivered, true
	case pb.WaitState_WAIT_STATE_CANCELLED:
		return core.WaitCancelled, true
	}
	return "", false
}

func outcomeToProto(o core.WaitOutcome) pb.WaitOutcome {
	switch o {
	case core.WaitOutcomeMet:
		return pb.WaitOutcome_WAIT_OUTCOME_MET
	case core.WaitOutcomeTimedOut:
		return pb.WaitOutcome_WAIT_OUTCOME_TIMED_OUT
	case core.WaitOutcomeCancelled:
		return pb.WaitOutcome_WAIT_OUTCOME_CANCELLED
	case core.WaitOutcomeFailed:
		return pb.WaitOutcome_WAIT_OUTCOME_FAILED
	}
	return pb.WaitOutcome_WAIT_OUTCOME_UNSPECIFIED
}

// pageToken is ListWaits' position: the last listed wait, in list order
// (created_at desc, id desc). It is opaque to clients.
type pageToken struct {
	CreatedAt time.Time `json:"c"`
	ID        string    `json:"i"`
}

func encodePageToken(w *core.Wait) string {
	data, _ := json.Marshal(pageToken{CreatedAt: w.CreatedAt.UTC(), ID: w.ID})
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodePageToken(s string) (*core.WaitCursor, error) {
	data, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	var tok pageToken
	if err := json.Unmarshal(data, &tok); err != nil {
		return nil, err
	}
	if tok.ID == "" || tok.CreatedAt.IsZero() {
		return nil, fmt.Errorf("incomplete page token")
	}
	return &core.WaitCursor{CreatedAt: tok.CreatedAt, ID: tok.ID}, nil
}
