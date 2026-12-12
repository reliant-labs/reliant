// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// The CRM sync (gtm_crm.proto) to and from the domain. One rpc per file
// (rpc_<name>.go); the conversions they share are here.

func crmCallOut(c *gtmsvc.CRMCall) *pb.GtmCrmCall {
	if c == nil {
		return nil
	}
	return &pb.GtmCrmCall{Tool: c.Tool, ArgumentsJson: string(c.Arguments), Method: c.Method, Path: c.Path, BodyJson: string(c.Body), IdPath: c.IDPath}
}

func crmRenderedOut(r *gtmsvc.CRMRendered) *pb.GtmCrmRendered {
	if r == nil {
		return nil
	}
	return &pb.GtmCrmRendered{
		Verb: r.Verb, Call: crmCallOut(r.Call), ReadCall: crmCallOut(r.ReadCall), CrmStage: r.CRMStage,
		InstructionsMd: r.InstructionsMD, SkipReason: r.SkipReason, WaitingOn: r.WaitingOn,
		CrmStageFrom: r.CRMStageFrom, CrmOwner: r.CRMOwner,
	}
}

func crmOutboxRowOut(r gtmsvc.CRMOutboxRow) *pb.GtmCrmOutboxRow {
	return &pb.GtmCrmOutboxRow{
		Id: r.ID, OrgId: r.OrgID, Kind: enumOut[pb.GtmCrmOutboxKind](r.Kind, pb.GtmCrmOutboxKind_value),
		Status:    enumOut[pb.GtmCrmOutboxStatus](r.Status, pb.GtmCrmOutboxStatus_value),
		ContactId: r.ContactID, AccountId: r.AccountID, ItemId: r.ItemID, CampaignId: r.CampaignID,
		PayloadJson: string(r.Payload), Attempts: r.Attempts, LastError: r.LastError, CrmSystem: r.CRMSystem, CrmRef: r.CRMRef,
		CreatedAt: timeOut(r.CreatedAt), DoneAt: optTimeOut(r.DoneAt), Rendered: crmRenderedOut(r.Rendered),
	}
}

func crmConnectorOut(c gtmsvc.CRMConnector) *pb.GtmCrmConnector {
	return &pb.GtmCrmConnector{
		Id: c.ID, OrgId: c.OrgID, Name: c.Name, Kind: enumOut[pb.GtmCrmConnectorKind](c.Kind, pb.GtmCrmConnectorKind_value),
		ServerOrIntegration: c.ServerOrIntegration, CrmSystem: c.CRMSystem, MappingJson: c.MappingJSON,
		InstructionsMd: c.InstructionsMD, Enabled: c.Enabled,
		Source:   enumOut[pb.GtmCrmConnectorSource](c.Source, pb.GtmCrmConnectorSource_value),
		Revision: c.Revision, UpdatedBy: c.UpdatedBy, CreatedAt: timeOut(c.CreatedAt), UpdatedAt: timeOut(c.UpdatedAt),
		SetupStateJson: c.SetupStateJSON,
	}
}

func gtmSettingsOut(s gtmsvc.Settings) *pb.GtmSettings {
	return &pb.GtmSettings{
		OrgId: s.OrgID, CrmIncludeBodies: s.CRMIncludeBodies, Revision: s.Revision, UpdatedBy: s.UpdatedBy, UpdatedAt: timeOut(s.UpdatedAt),
		Links: &pb.GtmLinkSettings{
			TaggingEnabled: s.Links.TaggingEnabled, SkipChannelTypes: s.Links.SkipChannelTypes,
			EmailContent: enumOut[pb.GtmUtmEmailContent](s.Links.EmailContent, pb.GtmUtmEmailContent_value),
		},
		EventPreferences: eventPreferencesOut(s.EventPreferences),
	}
}

// linkSettingsIn is an update's link settings; nil keeps them.
func linkSettingsIn(u *pb.GtmLinkSettingsUpdate) *gtmsvc.LinkSettingsInput {
	if u == nil {
		return nil
	}
	in := &gtmsvc.LinkSettingsInput{TaggingEnabled: u.TaggingEnabled, EmailContent: optEnumIn[gtmsvc.UTMEmailContent](u.EmailContent)}
	if u.SkipChannelTypes != nil {
		types := append([]string{}, u.SkipChannelTypes.GetTypes()...)
		in.SkipChannelTypes = &types
	}
	return in
}
