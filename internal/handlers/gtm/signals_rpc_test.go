// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

// The signal rpcs map enums by name, a monitor's queries per source, the
// score as unset or set, and UpdateSignal's links as keep, clear or set.
func TestSignalRPCsConvert(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	ctx := gtm.AuthedContext(t)
	posted := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	sig := gtmsvc.Signal{
		ID: "sig-1", MonitorID: "mon-1", Source: gtmsvc.SignalSourceHN, ExternalID: "hn:4123",
		URL: "https://news.ycombinator.com/item?id=4123", Title: "Ask HN: deploying a Go app?", PostedAt: &posted,
		Score: proto.Float64(0.82), Fit: true, DraftKind: gtmsvc.SignalDraftTalkingPoints, Status: gtmsvc.SignalNew,
		CreatedByKind: gtmsvc.WrittenByAgent, Revision: 1,
	}

	m.UpsertSignalMonitorFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpsertSignalMonitorInput) (gtmsvc.SignalMonitor, error) {
		asPerson(t, a)
		assert.Equal(t, map[string][]string{"hn": {`"deploy my app"`, "self-host"}}, in.Queries)
		assert.Equal(t, gtmsvc.SignalMonitorActive, in.Status)
		require.NotNil(t, in.MinScore)
		assert.InDelta(t, 0.7, *in.MinScore, 1e-9)
		return gtmsvc.SignalMonitor{ID: "mon-1", Name: in.Name, Queries: in.Queries, MinScore: *in.MinScore, Status: in.Status, Revision: 1}, nil
	}
	up, err := svc.UpsertSignalMonitor(ctx, connect.NewRequest(&pb.UpsertSignalMonitorRequest{
		OrgId: testOrg, Name: "Deploy pain", MinScore: proto.Float64(0.7),
		Status: pb.GtmSignalMonitorStatus_GTM_SIGNAL_MONITOR_STATUS_ACTIVE,
		Queries: map[string]*pb.GtmSignalQueryList{
			"hn": {Queries: []string{`"deploy my app"`, "self-host"}},
		},
	}))
	require.NoError(t, err)
	mon := up.Msg.GetMonitor()
	assert.Equal(t, pb.GtmSignalMonitorStatus_GTM_SIGNAL_MONITOR_STATUS_ACTIVE, mon.GetStatus())
	assert.Equal(t, []string{`"deploy my app"`, "self-host"}, mon.GetQueries()["hn"].GetQueries())

	m.ListSignalsFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.ListSignalsInput) (gtmsvc.ListSignalsResult, error) {
		assert.Equal(t, []gtmsvc.SignalStatus{gtmsvc.SignalNew}, in.Statuses)
		assert.Equal(t, []gtmsvc.SignalSource{gtmsvc.SignalSourceHN}, in.Sources)
		require.NotNil(t, in.Since)
		assert.True(t, posted.Equal(*in.Since))
		assert.Nil(t, in.MinScore)
		return gtmsvc.ListSignalsResult{Signals: []gtmsvc.Signal{sig, {ID: "sig-2", Source: gtmsvc.SignalSourceManual}}, NewCount: 7}, nil
	}
	list, err := svc.ListSignals(ctx, connect.NewRequest(&pb.ListSignalsRequest{
		OrgId: testOrg, Statuses: []pb.GtmSignalStatus{pb.GtmSignalStatus_GTM_SIGNAL_STATUS_NEW},
		Sources: []pb.GtmSignalSource{pb.GtmSignalSource_GTM_SIGNAL_SOURCE_HN}, Since: timestamppb.New(posted),
	}))
	require.NoError(t, err)
	assert.Equal(t, int64(7), list.Msg.GetNewCount())
	require.Len(t, list.Msg.GetSignals(), 2)
	got := list.Msg.GetSignals()[0]
	assert.Equal(t, pb.GtmSignalSource_GTM_SIGNAL_SOURCE_HN, got.GetSource())
	assert.Equal(t, pb.GtmSignalDraftKind_GTM_SIGNAL_DRAFT_KIND_TALKING_POINTS, got.GetDraftKind())
	assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_AGENT, got.GetCreatedByKind())
	assert.InDelta(t, 0.82, got.GetScore(), 1e-9)
	assert.True(t, posted.Equal(got.GetPostedAt().AsTime()))
	assert.Nil(t, list.Msg.GetSignals()[1].Score, "a pasted signal has no score")

	m.UpdateSignalFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.UpdateSignalInput) (gtmsvc.Signal, error) {
		assert.Equal(t, gtmsvc.SignalReplied, in.Status)
		assert.Equal(t, int32(1), in.ExpectedRevision)
		require.NotNil(t, in.ContactID)
		assert.Empty(t, *in.ContactID, `"" clears the link`)
		assert.Nil(t, in.ItemID, "unset keeps the link")
		out := sig
		out.Status, out.RepliedURL, out.Revision = in.Status, in.RepliedURL, 2
		return out, nil
	}
	upd, err := svc.UpdateSignal(ctx, connect.NewRequest(&pb.UpdateSignalRequest{
		OrgId: testOrg, Id: "sig-1", ExpectedRevision: 1, Status: pb.GtmSignalStatus_GTM_SIGNAL_STATUS_REPLIED.Enum(),
		RepliedUrl: "https://news.ycombinator.com/item?id=4200", ContactId: proto.String(""),
	}))
	require.NoError(t, err)
	assert.Equal(t, pb.GtmSignalStatus_GTM_SIGNAL_STATUS_REPLIED, upd.Msg.GetSignal().GetStatus())

	m.GetAccessFunc = func(context.Context, gtmsvc.Actor) (gtmsvc.Access, error) { return gtmsvc.Access{Enabled: true}, nil }
	_, err = svc.UpdateSignal(ctx, connect.NewRequest(&pb.UpdateSignalRequest{
		OrgId: testOrg, Id: "sig-1", ExpectedRevision: 1, Status: pb.GtmSignalStatus_GTM_SIGNAL_STATUS_BELOW_THRESHOLD.Enum(),
	}))
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "BELOW_THRESHOLD is not a person's to set")
	assert.Equal(t, 1, m.CallCount("UpdateSignal"))
}

// The signal rpcs over the real domain and Postgres: a paste is stored once,
// a person's decision moves it, and an access token (an Agent) can neither
// turn a monitor on nor delete one.
func TestGtmSignalRPCs(t *testing.T) {
	svc, _ := matrixService(t)
	alice := sessionCtx(t, "alice")
	token := tokenCtx("alice", orgA)

	paste := &pb.CreateSignalRequest{
		OrgId: orgA, Url: "https://www.reddit.com/r/devops/comments/abc123/", Title: "Where do you deploy side projects?",
		WhereLabel: "r/devops", Kind: "story",
	}
	made, err := svc.CreateSignal(alice, connect.NewRequest(paste))
	require.NoError(t, err)
	assert.True(t, made.Msg.GetCreated())
	sig := made.Msg.GetSignal()
	assert.Equal(t, pb.GtmSignalSource_GTM_SIGNAL_SOURCE_MANUAL, sig.GetSource())
	assert.Equal(t, pb.GtmSignalStatus_GTM_SIGNAL_STATUS_NEW, sig.GetStatus())
	assert.Nil(t, sig.Score)
	again, err := svc.CreateSignal(alice, connect.NewRequest(paste))
	require.NoError(t, err)
	assert.False(t, again.Msg.GetCreated())
	assert.Equal(t, sig.GetId(), again.Msg.GetSignal().GetId())

	list, err := svc.ListSignals(alice, connect.NewRequest(&pb.ListSignalsRequest{OrgId: orgA}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetSignals(), 1)
	assert.Equal(t, int64(1), list.Msg.GetNewCount())

	upd, err := svc.UpdateSignal(alice, connect.NewRequest(&pb.UpdateSignalRequest{
		OrgId: orgA, Id: sig.GetId(), ExpectedRevision: sig.GetRevision(),
		Status: pb.GtmSignalStatus_GTM_SIGNAL_STATUS_DISMISSED.Enum(), DismissReason: "Not our audience.",
	}))
	require.NoError(t, err)
	assert.Equal(t, pb.GtmSignalStatus_GTM_SIGNAL_STATUS_DISMISSED, upd.Msg.GetSignal().GetStatus())
	got, err := svc.GetSignal(alice, connect.NewRequest(&pb.GetSignalRequest{OrgId: orgA, Id: sig.GetId()}))
	require.NoError(t, err)
	assert.Equal(t, "Not our audience.", got.Msg.GetSignal().GetDismissReason())

	queries := map[string]*pb.GtmSignalQueryList{"hn": {Queries: []string{"deploy", "self-host"}}}
	_, err = svc.UpsertSignalMonitor(token, connect.NewRequest(&pb.UpsertSignalMonitorRequest{
		OrgId: orgA, Name: "Deploy", Queries: queries, Status: pb.GtmSignalMonitorStatus_GTM_SIGNAL_MONITOR_STATUS_ACTIVE,
	}))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "only a person turns a monitor on")
	mon, err := svc.UpsertSignalMonitor(token, connect.NewRequest(&pb.UpsertSignalMonitorRequest{OrgId: orgA, Name: "Deploy", Queries: queries}))
	require.NoError(t, err)
	assert.Equal(t, pb.GtmSignalMonitorStatus_GTM_SIGNAL_MONITOR_STATUS_PAUSED, mon.Msg.GetMonitor().GetStatus())
	assert.Equal(t, []string{"deploy", "self-host"}, mon.Msg.GetMonitor().GetQueries()["hn"].GetQueries())

	mons, err := svc.ListSignalMonitors(alice, connect.NewRequest(&pb.ListSignalMonitorsRequest{OrgId: orgA}))
	require.NoError(t, err)
	require.Len(t, mons.Msg.GetMonitors(), 1)

	id := mon.Msg.GetMonitor().GetId()
	_, err = svc.DeleteSignalMonitor(token, connect.NewRequest(&pb.DeleteSignalMonitorRequest{OrgId: orgA, Id: id}))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "only a person deletes a monitor")
	_, err = svc.DeleteSignalMonitor(alice, connect.NewRequest(&pb.DeleteSignalMonitorRequest{OrgId: orgA, Id: id}))
	require.NoError(t, err)
}
