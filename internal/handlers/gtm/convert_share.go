// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

func shareLinkOut(l gtmsvc.ShareLink) *pb.GtmShareLink {
	return &pb.GtmShareLink{
		Id:                 l.ID,
		TargetKind:         enumOut[pb.GtmShareTargetKind](l.TargetKind, pb.GtmShareTargetKind_value),
		ItemId:             l.ItemID,
		AssetId:            l.AssetID,
		Status:             enumOut[pb.GtmShareLinkStatus](l.Status, pb.GtmShareLinkStatus_value),
		RecipientContactId: l.RecipientContactID,
		RecipientLabel:     l.RecipientLabel,
		Label:              l.Label,
		SnapshotTitle:      l.SnapshotTitle,
		SnapshotRevision:   l.SnapshotRevision,
		ExpiresAt:          optTimeOut(l.ExpiresAt),
		AllowDownload:      l.AllowDownload,
		NotifyOnView:       l.NotifyOnView,
		CreatedBy:          l.CreatedBy,
		CreatedByKind:      enumOut[pb.GtmActorKind](l.CreatedByKind, pb.GtmActorKind_value),
		ActivatedBy:        l.ActivatedBy,
		ActivatedAt:        optTimeOut(l.ActivatedAt),
		RevokedBy:          l.RevokedBy,
		RevokedAt:          optTimeOut(l.RevokedAt),
		ViewCount:          l.ViewCount,
		FirstViewedAt:      optTimeOut(l.FirstViewedAt),
		LastViewedAt:       optTimeOut(l.LastViewedAt),
		Revision:           l.Revision,
		CreatedAt:          timeOut(l.CreatedAt),
		UpdatedAt:          timeOut(l.UpdatedAt),
		Url:                l.URL,
		Live:               l.Live,
	}
}

func shareLinksOut(ls []gtmsvc.ShareLink) []*pb.GtmShareLink {
	out := make([]*pb.GtmShareLink, 0, len(ls))
	for _, l := range ls {
		out = append(out, shareLinkOut(l))
	}
	return out
}

func shareViewsOut(vs []gtmsvc.ShareView) []*pb.GtmShareView {
	out := make([]*pb.GtmShareView, 0, len(vs))
	for _, v := range vs {
		out = append(out, &pb.GtmShareView{
			Id:       v.ID,
			LinkId:   v.LinkID,
			ViewedAt: timeOut(v.ViewedAt),
			Kind:     enumOut[pb.GtmShareViewKind](v.Kind, pb.GtmShareViewKind_value),
			Client:   enumOut[pb.GtmShareClient](v.Client, pb.GtmShareClient_value),
		})
	}
	return out
}
