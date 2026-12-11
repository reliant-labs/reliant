// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"time"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// Events (gtm_events.proto) to and from the domain. One rpc per file
// (rpc_<name>.go); the conversions they share are here.

func sourceKindIn(k pb.GtmEventSourceKind) gtmsvc.EventSourceKind {
	return enumIn[gtmsvc.EventSourceKind](k)
}

func sourceKindOut(k gtmsvc.EventSourceKind) pb.GtmEventSourceKind {
	return enumOut[pb.GtmEventSourceKind](k, pb.GtmEventSourceKind_value)
}

// dateIn is a request's "YYYY-MM-DD"; "" is unset. Another is a
// *ValidationError naming field.
func dateIn(field, s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return nil, &gtmsvc.ValidationError{Field: field, Reason: "a date, YYYY-MM-DD"}
	}
	return &t, nil
}

func dateOut(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.DateOnly)
}

func optDateOut(t *time.Time) string {
	if t == nil {
		return ""
	}
	return dateOut(*t)
}

func optFloat32(v *float64) *float32 {
	if v == nil {
		return nil
	}
	f := float32(*v)
	return &f
}

func optFloat64(v *float32) *float64 {
	if v == nil {
		return nil
	}
	f := float64(*v)
	return &f
}

func eventOut(e gtmsvc.Event) *pb.GtmEvent {
	return &pb.GtmEvent{
		Id: e.ID, OrgId: e.OrgID, Name: e.Name, StartsOn: dateOut(e.StartsOn), EndsOn: dateOut(e.EndsOn),
		StartsAt: optTimeOut(e.StartsAt), EndsAt: optTimeOut(e.EndsAt), Online: e.Online,
		City: e.City, Country: e.Country, Venue: e.Venue, Latitude: e.Latitude, Longitude: e.Longitude, Url: e.URL,
		CostMinor: e.CostMinor, Currency: e.Currency, CostNote: e.CostNote,
		Placement:       enumOut[pb.GtmEventPlacement](e.Placement, pb.GtmEventPlacement_value),
		PlacementReason: e.PlacementReason, AudienceFit: optFloat32(e.AudienceFit), FitReason: e.FitReason,
		SizeNote: e.SizeNote, CfpUrl: e.CFPURL, CfpDeadline: optDateOut(e.CFPDeadline),
		Status:       enumOut[pb.GtmEventStatus](e.Status, pb.GtmEventStatus_value),
		StatusReason: e.StatusReason, StatusChangedBy: e.StatusChangedBy,
		StatusChangedByKind: enumOut[pb.GtmActorKind](e.StatusChangedByKind, pb.GtmActorKind_value),
		StatusChangedAt:     optTimeOut(e.StatusChangedAt),
		CampaignId:          e.CampaignID, NotesMd: e.NotesMD, SourceKind: sourceKindOut(e.SourceKind), SourceRef: e.SourceRef,
		SourceId: e.SourceID, CreatedBy: e.CreatedBy,
		CreatedByKind: enumOut[pb.GtmActorKind](e.CreatedByKind, pb.GtmActorKind_value),
		UpdatedBy:     e.UpdatedBy,
		UpdatedByKind: enumOut[pb.GtmActorKind](e.UpdatedByKind, pb.GtmActorKind_value),
		Revision:      e.Revision, CreatedAt: timeOut(e.CreatedAt), UpdatedAt: timeOut(e.UpdatedAt),
	}
}

func eventContactOut(c gtmsvc.EventContact) *pb.GtmEventContact {
	return &pb.GtmEventContact{
		EventId: c.EventID, ContactId: c.ContactID,
		Role:   enumOut[pb.GtmEventContactRole](c.Role, pb.GtmEventContactRole_value),
		NoteMd: c.NoteMD, FollowUpItemId: c.FollowUpItemID, CreatedBy: c.CreatedBy,
		CreatedByKind: enumOut[pb.GtmActorKind](c.CreatedByKind, pb.GtmActorKind_value),
		UpdatedBy:     c.UpdatedBy, Revision: c.Revision, CreatedAt: timeOut(c.CreatedAt), UpdatedAt: timeOut(c.UpdatedAt),
		ContactName: c.ContactName, ContactEmail: c.ContactEmail,
	}
}

func eventContactsOut(cs []gtmsvc.EventContact) []*pb.GtmEventContact {
	out := make([]*pb.GtmEventContact, 0, len(cs))
	for _, c := range cs {
		out = append(out, eventContactOut(c))
	}
	return out
}

func eventSourceOut(s gtmsvc.EventSource) *pb.GtmEventSource {
	return &pb.GtmEventSource{
		Id: s.ID, Kind: sourceKindOut(s.Kind), Url: s.URL, Label: s.Label, Enabled: s.Enabled,
		LastReadAt: optTimeOut(s.LastReadAt), LastCount: s.LastCount, LastError: s.LastError, Seeded: s.Seeded,
		CreatedBy: s.CreatedBy, Revision: s.Revision, CreatedAt: timeOut(s.CreatedAt), UpdatedAt: timeOut(s.UpdatedAt),
	}
}

func eventPreferencesOut(p gtmsvc.EventPreferences) *pb.GtmEventPreferences {
	return &pb.GtmEventPreferences{
		HomeLabel: p.HomeLabel, HomeCities: p.HomeCities, HomeLatitude: p.HomeLatitude, HomeLongitude: p.HomeLongitude,
		HomeRadiusKm: p.HomeRadiusKm, HomeTimeZone: p.HomeTimeZone, ElsewhereRuleMd: p.ElsewhereRuleMD,
		Flagships: p.Flagships, Topics: p.Topics,
	}
}

func eventPreferencesIn(p *pb.GtmEventPreferences) gtmsvc.EventPreferences {
	return gtmsvc.EventPreferences{
		HomeLabel: p.GetHomeLabel(), HomeCities: p.GetHomeCities(), HomeLatitude: p.HomeLatitude, HomeLongitude: p.HomeLongitude,
		HomeRadiusKm: p.GetHomeRadiusKm(), HomeTimeZone: p.GetHomeTimeZone(), ElsewhereRuleMD: p.GetElsewhereRuleMd(),
		Flagships: p.GetFlagships(), Topics: p.GetTopics(),
	}
}

func briefEventOut(e *gtmsvc.BriefEvent) *pb.GtmBriefEvent {
	if e == nil {
		return nil
	}
	return &pb.GtmBriefEvent{
		Id: e.ID, Name: e.Name, StartsOn: dateOut(e.StartsOn), EndsOn: dateOut(e.EndsOn), Online: e.Online,
		City: e.City, Country: e.Country, Venue: e.Venue, Url: e.URL, Status: string(e.Status), NotesMd: e.NotesMD,
		ContactRole: string(e.ContactRole), ContactNoteMd: e.ContactNoteMD,
	}
}
