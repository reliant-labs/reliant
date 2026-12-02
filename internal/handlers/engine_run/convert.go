package engine_run

import (
	"encoding/base64"
	"encoding/json"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Engine's statuses from reliant.v1's state and stop reason, and from the
// store's status: one table each, both onto the same six (store's
// EngineRunStatusOf is the source of the mapping).
var (
	storeStatusToProto = map[store.EngineRunStatus]pb.RunStatus{
		store.EngineRunPending:   pb.RunStatus_RUN_STATUS_PENDING,
		store.EngineRunRunning:   pb.RunStatus_RUN_STATUS_RUNNING,
		store.EngineRunPaused:    pb.RunStatus_RUN_STATUS_PAUSED,
		store.EngineRunCompleted: pb.RunStatus_RUN_STATUS_COMPLETED,
		store.EngineRunFailed:    pb.RunStatus_RUN_STATUS_FAILED,
		store.EngineRunCanceled:  pb.RunStatus_RUN_STATUS_CANCELED,
	}
	protoStatusToStore = func() map[pb.RunStatus]store.EngineRunStatus {
		m := make(map[pb.RunStatus]store.EngineRunStatus, len(storeStatusToProto))
		for k, v := range storeStatusToProto {
			m[v] = k
		}
		return m
	}()
)

// isTerminal reports a status a run never leaves.
func isTerminal(s pb.RunStatus) bool {
	switch s {
	case pb.RunStatus_RUN_STATUS_COMPLETED, pb.RunStatus_RUN_STATUS_FAILED, pb.RunStatus_RUN_STATUS_CANCELED:
		return true
	}
	return false
}

// statusOfV1 is a reliant.v1 run's Engine status.
func statusOfV1(r *reliantv1.Run) pb.RunStatus {
	return storeStatusToProto[store.EngineRunStatusOf(int(r.GetState()), int(r.GetStopReason()))]
}

// runFromV1 is the Engine Run of a reliant.v1 run and its Engine record
// (rec nil: a run the caller owns that was not started through Engine).
func runFromV1(r *reliantv1.Run, rec *store.EngineRunView) *pb.Run {
	out := &pb.Run{
		Id:         r.GetId(),
		Workflow:   r.GetWorkflowName(),
		Status:     statusOfV1(r),
		Outcome:    r.GetOutcome(),
		Metadata:   map[string]string{},
		CreateTime: msTime(r.GetCreatedAtMs()),
	}
	if isTerminal(out.Status) && r.GetCompletedAtMs() > 0 {
		out.CompleteTime = msTime(r.GetCompletedAtMs())
	}
	if rec != nil {
		out.Workflow = rec.Workflow
		out.EndUser = rec.EndUser
		out.Metadata = rec.Metadata
	}
	return out
}

// runFromView is the Engine Run of a listed engine_runs row.
func runFromView(v store.EngineRunView) *pb.Run {
	out := &pb.Run{
		Id:         v.RunID,
		Workflow:   v.Workflow,
		Status:     storeStatusToProto[v.Status],
		Outcome:    v.Outcome,
		EndUser:    v.EndUser,
		Metadata:   v.Metadata,
		CreateTime: timestamppb.New(v.CreatedAt),
	}
	if out.Metadata == nil {
		out.Metadata = map[string]string{}
	}
	if isTerminal(out.Status) && v.CompletedAt != nil {
		out.CompleteTime = timestamppb.New(*v.CompletedAt)
	}
	return out
}

func msTime(ms int64) *timestamppb.Timestamp {
	if ms <= 0 {
		return nil
	}
	return timestamppb.New(time.UnixMilli(ms))
}

// eventToProto is one run log event on the wire. A payload that is not a
// JSON object (never written; the log stores objects) is sent empty rather
// than failing the stream.
func eventToProto(e core.RunLogEvent) *pb.RunEvent {
	payload := &structpb.Struct{}
	if len(e.Payload) > 0 {
		_ = protojson.Unmarshal(e.Payload, payload)
	}
	return &pb.RunEvent{
		RunId:      e.RunID,
		Seq:        e.Seq,
		Type:       string(e.Type),
		Version:    int32(e.Version),
		WorkflowId: e.WorkflowID,
		Payload:    payload,
		OccurTime:  timestamppb.New(e.OccurredAt),
	}
}

// pageToken is ListRuns' opaque cursor: the keyset position after a page.
type pageToken struct {
	CreatedAt time.Time `json:"t"`
	RunID     string    `json:"r"`
}

func encodePageToken(c store.EngineRunCursor) string {
	b, _ := json.Marshal(pageToken{CreatedAt: c.CreatedAt.UTC(), RunID: c.RunID})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodePageToken(s string) (*store.EngineRunCursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, false
	}
	var t pageToken
	if err := json.Unmarshal(b, &t); err != nil || t.RunID == "" || t.CreatedAt.IsZero() {
		return nil, false
	}
	return &store.EngineRunCursor{CreatedAt: t.CreatedAt, RunID: t.RunID}, true
}
