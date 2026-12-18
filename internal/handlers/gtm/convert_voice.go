// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"slices"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// Voice and messaging (gtm_voice.proto) to and from the domain.

// stringListIn is a set list as a replacement (possibly empty), nil when
// unset (leave alone).
func stringListIn(l *pb.GtmVoiceStringList) *[]string {
	if l == nil {
		return nil
	}
	v := slices.Clone(l.GetValues())
	if v == nil {
		v = []string{}
	}
	return &v
}

func styleGuideOut(g gtmsvc.StyleGuide) *pb.GtmStyleGuide {
	return &pb.GtmStyleGuide{
		Id:        g.ID,
		OrgId:     g.OrgID,
		Scope:     enumOut[pb.GtmStyleScope](g.Scope, pb.GtmStyleScope_value),
		ScopeRef:  g.ScopeRef,
		GuideMd:   g.GuideMD,
		Revision:  g.Revision,
		CreatedBy: g.CreatedBy,
		UpdatedBy: g.UpdatedBy,
		CreatedAt: timeOut(g.CreatedAt),
		UpdatedAt: timeOut(g.UpdatedAt),
	}
}

func styleGuidesOut(gs []gtmsvc.StyleGuide) []*pb.GtmStyleGuide {
	out := make([]*pb.GtmStyleGuide, 0, len(gs))
	for _, g := range gs {
		out = append(out, styleGuideOut(g))
	}
	return out
}

func angleOut(a gtmsvc.Angle) *pb.GtmAngle {
	proofs := make([]*pb.GtmAngleProof, 0, len(a.Proofs))
	for _, p := range a.Proofs {
		proofs = append(proofs, &pb.GtmAngleProof{ClaimId: p.ClaimID, Text: p.Text, Status: string(p.Status)})
	}
	return &pb.GtmAngle{
		Id:         a.ID,
		OrgId:      a.OrgID,
		Key:        a.Key,
		Name:       a.Name,
		AudienceMd: a.AudienceMD,
		KeyPoints:  a.KeyPoints,
		Dos:        a.Dos,
		Donts:      a.Donts,
		Status:     enumOut[pb.GtmAngleStatus](a.Status, pb.GtmAngleStatus_value),
		Source:     enumOut[pb.GtmAngleSource](a.Source, pb.GtmAngleSource_value),
		Proofs:     proofs,
		Revision:   a.Revision,
		CreatedBy:  a.CreatedBy,
		UpdatedBy:  a.UpdatedBy,
		CreatedAt:  timeOut(a.CreatedAt),
		UpdatedAt:  timeOut(a.UpdatedAt),
	}
}

func optAngleOut(a *gtmsvc.Angle) *pb.GtmAngle {
	if a == nil {
		return nil
	}
	return angleOut(*a)
}

func anglesOut(as []gtmsvc.Angle) []*pb.GtmAngle {
	out := make([]*pb.GtmAngle, 0, len(as))
	for _, a := range as {
		out = append(out, angleOut(a))
	}
	return out
}

func draftingBriefOut(b gtmsvc.DraftingBrief) *pb.GtmDraftingBrief {
	out := &pb.GtmDraftingBrief{
		Note:          b.Note,
		Angle:         optAngleOut(b.Angle),
		AngleFrom:     b.AngleFrom,
		AngleNote:     b.AngleNote,
		PositioningMd: b.PositioningMD,
		Audiences:     b.Audiences,
		Format:        string(b.Format),
		Truncated:     b.Truncated,
		Event:         briefEventOut(b.Event),
	}
	for _, g := range b.Guides {
		out.Guides = append(out.Guides, &pb.GtmBriefGuide{
			Scope:     enumOut[pb.GtmStyleScope](g.Scope, pb.GtmStyleScope_value),
			ScopeRef:  g.ScopeRef,
			Label:     g.Label,
			GuideMd:   g.GuideMD,
			Truncated: g.Truncated,
		})
	}
	if c := b.Channel; c != nil {
		out.Channel = &pb.GtmBriefChannel{Id: c.ID, Key: c.Key, Name: c.Name, ManualInstructionsMd: c.ManualInstructionsMD}
	}
	if n := b.SuppressedCount; n != nil {
		v := count32(*n)
		out.SuppressedCount = &v
	}
	for _, c := range b.Caps {
		out.Caps = append(out.Caps, &pb.GtmBriefCap{Name: c.Name, Value: c.Value})
	}
	out.Outcomes = briefOutcomesOut(b.Outcomes)
	return out
}

func briefOutcomesOut(o *gtmsvc.BriefOutcomes) *pb.GtmBriefOutcomes {
	if o == nil {
		return nil
	}
	out := &pb.GtmBriefOutcomes{Note: o.Note, Scope: o.Scope, Contacts: count32(o.Contacts), ChannelsNote: o.ChannelsNote}
	for _, g := range o.Groups {
		out.Groups = append(out.Groups, &pb.GtmOutcomeGroup{
			Dimension: g.Dimension, Key: g.Key, TooFew: g.TooFew,
			Sent: count32(g.Sent), Replied: count32(g.Replied), Meeting: count32(g.Meeting), NotAFit: count32(g.NotAFit),
		})
	}
	for _, r := range o.Reasons {
		out.Reasons = append(out.Reasons, &pb.GtmOutcomeReason{Source: r.Source, Text: r.Text})
	}
	for _, c := range o.Channels {
		out.Channels = append(out.Channels, &pb.GtmOutcomeChannel{
			UtmSource: c.UTMSource, ChannelId: c.ChannelID, TooFew: c.TooFew, VisitorDays: c.VisitorDays, Signups: c.Signups, Partial: c.Partial,
		})
	}
	return out
}
