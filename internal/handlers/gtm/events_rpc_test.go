// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
)

// The events rpcs map days as "YYYY-MM-DD", enums by name, and the
// preferences whole, both ways.
func TestEventRPCsConvert(t *testing.T) {
	t.Parallel()
	svc, m := mocked(t)
	ctx := gtm.AuthedContext(t)
	day := func(s string) time.Time {
		d, err := time.Parse(time.DateOnly, s)
		require.NoError(t, err)
		return d
	}
	cfp := day("2026-12-31")
	ev := gtmsvc.Event{
		ID: "ev-1", Name: "AI Engineer Europe", StartsOn: day("2027-02-17"), EndsOn: day("2027-02-19"), City: "London",
		Placement: gtmsvc.EventPlacementHighValue, PlacementReason: "On the rule.", AudienceFit: proto.Float64(0.9),
		CFPDeadline: &cfp, Status: gtmsvc.EventConsidering, SourceKind: gtmsvc.EventSourceConfsTech,
		CreatedByKind: gtmsvc.WrittenByAgent, Revision: 3,
	}
	m.UpsertEventFunc = func(_ context.Context, a gtmsvc.Actor, in gtmsvc.UpsertEventInput) (gtmsvc.UpsertEventResult, error) {
		asPerson(t, a)
		assert.Equal(t, day("2027-02-17"), in.StartsOn)
		require.NotNil(t, in.EndsOn)
		assert.Equal(t, day("2027-02-19"), *in.EndsOn)
		require.NotNil(t, in.CFPDeadline)
		assert.Equal(t, cfp, *in.CFPDeadline)
		assert.Equal(t, gtmsvc.EventPlacementHighValue, in.Placement)
		assert.Equal(t, gtmsvc.EventSourceConfsTech, in.SourceKind)
		require.NotNil(t, in.AudienceFit)
		assert.InDelta(t, 0.9, *in.AudienceFit, 1e-6)
		return gtmsvc.UpsertEventResult{Event: ev, Created: true}, nil
	}
	res, err := svc.UpsertEvent(ctx, connect.NewRequest(&pb.UpsertEventRequest{
		OrgId: testOrg, Name: "AI Engineer Europe", StartsOn: "2027-02-17", EndsOn: "2027-02-19", CfpDeadline: "2026-12-31",
		Placement: pb.GtmEventPlacement_GTM_EVENT_PLACEMENT_HIGH_VALUE, PlacementReason: "On the rule.", AudienceFit: proto.Float32(0.9),
		SourceKind: pb.GtmEventSourceKind_GTM_EVENT_SOURCE_KIND_CONFS_TECH, SourceRef: "https://ai.engineer/europe",
	}))
	require.NoError(t, err)
	out := res.Msg.GetEvent()
	assert.True(t, res.Msg.GetCreated())
	assert.Equal(t, "2027-02-17", out.GetStartsOn())
	assert.Equal(t, "2027-02-19", out.GetEndsOn())
	assert.Equal(t, "2026-12-31", out.GetCfpDeadline())
	assert.Equal(t, pb.GtmEventSourceKind_GTM_EVENT_SOURCE_KIND_CONFS_TECH, out.GetSourceKind())
	assert.Equal(t, pb.GtmEventStatus_GTM_EVENT_STATUS_CONSIDERING, out.GetStatus())
	assert.Equal(t, pb.GtmActorKind_GTM_ACTOR_KIND_AGENT, out.GetCreatedByKind())

	_, err = svc.UpsertEvent(ctx, connect.NewRequest(&pb.UpsertEventRequest{OrgId: testOrg, Name: "X", StartsOn: "2027-02-30"}))
	assert.Error(t, err, "not a date: refused before the domain")
	assert.Zero(t, m.CallCount("UpsertEvent")-1)

	m.ListEventsFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.ListEventsInput) (gtmsvc.ListEventsResult, error) {
		require.NotNil(t, in.From)
		require.NotNil(t, in.To)
		assert.Equal(t, day("2027-02-01"), *in.From)
		assert.Equal(t, []gtmsvc.EventStatus{gtmsvc.EventRegistered}, in.Statuses)
		return gtmsvc.ListEventsResult{Events: []gtmsvc.Event{ev}}, nil
	}
	list, err := svc.ListEvents(ctx, connect.NewRequest(&pb.ListEventsRequest{
		OrgId: testOrg, From: "2027-02-01", To: "2027-03-01", Statuses: []pb.GtmEventStatus{pb.GtmEventStatus_GTM_EVENT_STATUS_REGISTERED},
	}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetEvents(), 1)

	m.UpdateEventPreferencesFunc = func(_ context.Context, _ gtmsvc.Actor, in gtmsvc.UpdateEventPreferencesInput) (gtmsvc.Settings, error) {
		assert.Equal(t, int32(2), in.ExpectedRevision)
		assert.Equal(t, []string{"Miami", "Miami Beach"}, in.Preferences.HomeCities)
		return gtmsvc.Settings{OrgID: testOrg, Revision: 3, EventPreferences: in.Preferences}, nil
	}
	set, err := svc.UpdateGtmEventPreferences(ctx, connect.NewRequest(&pb.UpdateGtmEventPreferencesRequest{
		OrgId: testOrg, ExpectedRevision: 2,
		Preferences: &pb.GtmEventPreferences{HomeLabel: "Miami, FL", HomeCities: []string{"Miami", "Miami Beach"}, HomeLatitude: proto.Float64(25.76), HomeLongitude: proto.Float64(-80.19), HomeRadiusKm: 40},
	}))
	require.NoError(t, err)
	assert.Equal(t, "Miami, FL", set.Msg.GetSettings().GetEventPreferences().GetHomeLabel())
	assert.InDelta(t, 25.76, set.Msg.GetSettings().GetEventPreferences().GetHomeLatitude(), 1e-9)
}
