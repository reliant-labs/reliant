package daemon_registry

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinemonitor"
)

const (
	defaultHistoryRange = 24 * time.Hour
	// maxHistoryPoints is how many points an answer may have; the step is the
	// shortest of historySteps that keeps to it.
	maxHistoryPoints = 360
	maxHistoryAlerts = 100
	maxAlertWriters  = 5
)

var historySteps = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour}

// GetMachineHistory returns the samples of one of the caller's machines
// (machine_samples) in steps, and its alerts.
func (s *Service) GetMachineHistory(
	ctx context.Context,
	req *connect.Request[pb.GetMachineHistoryRequest],
) (*connect.Response[pb.GetMachineHistoryResponse], error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok {
		return nil, svcerr.ErrUnauthenticated
	}
	if req.Msg.GetDaemonId() == "" {
		return nil, svcerr.InvalidArgument("daemon_id is required")
	}
	seconds := req.Msg.GetRangeSeconds()
	if seconds < 0 || seconds > int64(machinemonitor.SampleRetention/time.Second) {
		return nil, svcerr.InvalidArgument("range_seconds must be between 0 and 7 days")
	}
	span := time.Duration(seconds) * time.Second
	if span == 0 {
		span = defaultHistoryRange
	}
	daemon, err := s.deps.Repo.GetDaemon(ctx, req.Msg.GetDaemonId())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get daemon"))
	}
	if !authz.CanReadMachine(ctx, userID, daemon) {
		return nil, svcerr.NotFound("daemon")
	}
	if s.deps.Samples == nil || s.deps.Alerts == nil {
		return nil, svcerr.Unavailable("machine history is not available")
	}

	step := historyStep(span)
	now := time.Now().UTC()
	// On a whole step, so that reading again moves no point.
	from := now.Add(-span).Truncate(step)
	points, err := s.deps.Samples.MachineHistory(ctx, daemon.UserID, daemon.ID, from, now, step)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the machine's history"))
	}
	alerts, err := s.deps.Alerts.ListMachineAlerts(ctx, daemon.UserID, daemon.ID, from, maxHistoryAlerts)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the machine's alerts"))
	}
	// What wrote to the disk while it held everything up.
	var windows []core.WriterWindow
	for _, a := range alerts {
		if a.Kind == core.MachineAlertDiskSaturated {
			w := core.WriterWindow{ID: a.ID, From: a.StartedAt.Add(-machinemonitor.SaturatedLead), To: now}
			if a.EndedAt != nil {
				w.To = *a.EndedAt
			}
			windows = append(windows, w)
		}
	}
	writers, err := s.deps.Samples.MachineWriters(ctx, daemon.UserID, daemon.ID, windows, maxAlertWriters)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read what wrote to the machine's disk"))
	}
	resp := &pb.GetMachineHistoryResponse{StepSeconds: int64(step / time.Second)}
	for _, p := range points {
		resp.Points = append(resp.Points, historyPointToProto(p))
	}
	for _, a := range alerts {
		alert := machineAlertToProto(a)
		for _, w := range writers[a.ID] {
			alert.Writers = append(alert.Writers, &pb.MachineAlertWriter{
				Kind: machinemonitor.WriterKindToProto(w.Kind), Name: w.Name, ChatId: w.ChatID, ChatTitle: w.ChatTitle, Bytes: w.Bytes,
			})
		}
		resp.Alerts = append(resp.Alerts, alert)
	}
	return connect.NewResponse(resp), nil
}

func historyStep(span time.Duration) time.Duration {
	for _, step := range historySteps {
		if span/step <= maxHistoryPoints {
			return step
		}
	}
	return historySteps[len(historySteps)-1]
}

func historyPointToProto(p core.MachineHistoryPoint) *pb.MachineHistoryPoint {
	return &pb.MachineHistoryPoint{
		At:           timestamppb.New(p.At),
		CpuBusyRatio: p.CPUBusy, LoadPerCpu: p.LoadPerCPU, MemoryUsedRatio: p.MemUsed, DiskUsedRatio: p.DiskUsed,
		CpuPressure: p.CPUSome, MemoryPressure: p.MemSome, IoPressure: p.IOSome, IoFullPressure: p.IOFull,
		DiskBusyRatio: p.DiskBusy, DiskRequestMs: p.DiskRequestMs,
	}
}

func machineAlertToProto(a core.MachineAlert) *pb.MachineAlert {
	out := &pb.MachineAlert{
		Id: a.ID, Kind: machinemonitor.KindToProto(a.Kind), Value: a.Value, Peak: a.Peak, Volume: a.Volume,
		StartedAt: timestamppb.New(a.StartedAt),
	}
	if a.EndedAt != nil {
		out.EndedAt = timestamppb.New(*a.EndedAt)
	}
	return out
}
