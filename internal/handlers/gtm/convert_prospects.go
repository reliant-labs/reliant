// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// Prospects (gtm_prospects.proto) to and from the domain. One rpc per file
// (rpc_<name>.go); the conversions they share are here.

func accountOut(a gtmsvc.Account) *pb.GtmAccount {
	return &pb.GtmAccount{
		Id: a.ID, OrgId: a.OrgID, Name: a.Name, Domain: a.Domain, Website: a.Website, NotesMd: a.NotesMD, ResearchMd: a.ResearchMD,
		Source: enumOut[pb.GtmProspectSource](a.Source, pb.GtmProspectSource_value), SourceRef: a.SourceRef, SourceUrl: a.SourceURL,
		CrmSystem: a.CRMSystem, CrmId: a.CRMID, Revision: a.Revision, CreatedBy: a.CreatedBy, UpdatedBy: a.UpdatedBy,
		CreatedAt: timeOut(a.CreatedAt), UpdatedAt: timeOut(a.UpdatedAt), Suppressed: a.Suppressed,
	}
}

func campaignContactOut(c gtmsvc.CampaignContact) *pb.GtmCampaignContact {
	return &pb.GtmCampaignContact{
		OrgId: c.OrgID, CampaignId: c.CampaignID, ContactId: c.ContactID,
		Status: enumOut[pb.GtmProspectStatus](c.Status, pb.GtmProspectStatus_value), StatusReason: c.StatusReason,
		LastItemId: c.LastItemID, StatusChangedBy: c.StatusChangedBy,
		StatusChangedByKind: enumOut[pb.GtmActorKind](c.StatusChangedByKind, pb.GtmActorKind_value),
		StatusChangedAt:     timeOut(c.StatusChangedAt), Revision: c.Revision, CreatedBy: c.CreatedBy,
		CreatedAt: timeOut(c.CreatedAt), UpdatedAt: timeOut(c.UpdatedAt),
	}
}

func contactOut(c gtmsvc.Contact) *pb.GtmContact {
	out := &pb.GtmContact{
		Id: c.ID, OrgId: c.OrgID, AccountId: c.AccountID, Name: c.Name, Title: c.Title, Email: c.Email,
		LinkedinUrl: c.LinkedInURL, Segment: c.Segment, NotesMd: c.NotesMD, ResearchMd: c.ResearchMD,
		Source: enumOut[pb.GtmProspectSource](c.Source, pb.GtmProspectSource_value), SourceRef: c.SourceRef, SourceUrl: c.SourceURL,
		CrmSystem: c.CRMSystem, CrmId: c.CRMID, Revision: c.Revision, CreatedBy: c.CreatedBy, UpdatedBy: c.UpdatedBy,
		CreatedAt: timeOut(c.CreatedAt), UpdatedAt: timeOut(c.UpdatedAt), Suppressed: c.Suppressed,
		AccountName: c.AccountName, AccountDomain: c.AccountDomain,
	}
	if c.Campaign != nil {
		out.Campaign = campaignContactOut(*c.Campaign)
	}
	out.SourceRefDuplicateOf = c.SourceRefDuplicateOf
	for _, w := range c.WorkAttempts {
		out.WorkAttempts = append(out.WorkAttempts, workAttemptOut(w))
	}
	return out
}

func workAttemptOut(w gtmsvc.WorkAttempt) *pb.GtmWorkAttempt {
	out := &pb.GtmWorkAttempt{
		WorkflowKey: w.WorkflowKey, SubjectKind: enumOut[pb.GtmWorkSubjectKind](w.SubjectKind, pb.GtmWorkSubjectKind_value),
		SubjectId: w.SubjectID, State: enumOut[pb.GtmWorkState](w.State, pb.GtmWorkState_value), Attempts: w.Attempts,
		LastError: w.LastError, UpdatedAt: timeOut(w.UpdatedAt),
	}
	if w.LeaseUntil != nil {
		out.LeaseUntil = timeOut(*w.LeaseUntil)
	}
	if w.NextEligibleAt != nil {
		out.NextEligibleAt = timeOut(*w.NextEligibleAt)
	}
	return out
}
