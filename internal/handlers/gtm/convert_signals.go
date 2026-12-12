// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// Signals (gtm_signals.proto) to and from the domain. One rpc per file
// (rpc_<name>.go); the conversions they share are here.

func signalQueriesIn(qs map[string]*pb.GtmSignalQueryList) map[string][]string {
	if len(qs) == 0 {
		return nil
	}
	out := make(map[string][]string, len(qs))
	for k, v := range qs {
		out[k] = v.GetQueries()
	}
	return out
}

func signalQueriesOut(qs map[string][]string) map[string]*pb.GtmSignalQueryList {
	out := make(map[string]*pb.GtmSignalQueryList, len(qs))
	for k, v := range qs {
		out[k] = &pb.GtmSignalQueryList{Queries: v}
	}
	return out
}

func signalMonitorOut(m gtmsvc.SignalMonitor) *pb.GtmSignalMonitor {
	return &pb.GtmSignalMonitor{
		Id: m.ID, Name: m.Name, BriefMd: m.BriefMD, Queries: signalQueriesOut(m.Queries), ExcludeTerms: m.ExcludeTerms,
		MinScore: m.MinScore, CampaignId: m.CampaignID,
		Status:        enumOut[pb.GtmSignalMonitorStatus](m.Status, pb.GtmSignalMonitorStatus_value),
		CreatedBy:     m.CreatedBy,
		CreatedByKind: enumOut[pb.GtmActorKind](m.CreatedByKind, pb.GtmActorKind_value),
		UpdatedBy:     m.UpdatedBy,
		UpdatedByKind: enumOut[pb.GtmActorKind](m.UpdatedByKind, pb.GtmActorKind_value),
		Revision:      m.Revision, CreatedAt: timeOut(m.CreatedAt), UpdatedAt: timeOut(m.UpdatedAt),
	}
}

func signalOut(s gtmsvc.Signal) *pb.GtmSignal {
	return &pb.GtmSignal{
		Id: s.ID, MonitorId: s.MonitorID,
		Source:     enumOut[pb.GtmSignalSource](s.Source, pb.GtmSignalSource_value),
		ExternalId: s.ExternalID, Url: s.URL, Kind: s.Kind, WhereLabel: s.WhereLabel, Author: s.Author, Title: s.Title,
		Excerpt: s.Excerpt, PostedAt: optTimeOut(s.PostedAt), Score: s.Score, Fit: s.Fit, Why: s.Why, DraftMd: s.DraftMD,
		DraftKind:  enumOut[pb.GtmSignalDraftKind](s.DraftKind, pb.GtmSignalDraftKind_value),
		Status:     enumOut[pb.GtmSignalStatus](s.Status, pb.GtmSignalStatus_value),
		RepliedUrl: s.RepliedURL, DecidedBy: s.DecidedBy, DecidedAt: optTimeOut(s.DecidedAt), DismissReason: s.DismissReason,
		ContactId: s.ContactID, ItemId: s.ItemID, RunId: s.RunID, CreatedBy: s.CreatedBy,
		CreatedByKind: enumOut[pb.GtmActorKind](s.CreatedByKind, pb.GtmActorKind_value),
		DigestedAt:    optTimeOut(s.DigestedAt), Revision: s.Revision, CreatedAt: timeOut(s.CreatedAt), UpdatedAt: timeOut(s.UpdatedAt),
	}
}

func signalsOut(ss []gtmsvc.Signal) []*pb.GtmSignal {
	out := make([]*pb.GtmSignal, 0, len(ss))
	for _, s := range ss {
		out = append(out, signalOut(s))
	}
	return out
}
