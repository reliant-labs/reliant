// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

func threadStateOut(s gtmsvc.ThreadState) *pb.GtmItemThreadState {
	return &pb.GtmItemThreadState{
		ItemId:              s.ItemID,
		GmailThreadId:       s.GmailThreadID,
		NeedsResponse:       s.NeedsResponse,
		LastInboundAt:       optTimeOut(s.LastInboundAt),
		ResponseDismissedAt: optTimeOut(s.ResponseDismissedAt),
		ResponseDismissedBy: s.ResponseDismissedBy,
		SentBy:              s.SentBy,
	}
}

func threadMessagesOut(ms []gtmsvc.ThreadMessage) []*pb.GtmEmailMessage {
	out := make([]*pb.GtmEmailMessage, 0, len(ms))
	for _, m := range ms {
		out = append(out, &pb.GtmEmailMessage{
			Id:              m.ID,
			ItemId:          m.ItemID,
			GmailMessageId:  m.GmailMessageID,
			GmailThreadId:   m.GmailThreadID,
			Direction:       enumOut[pb.GtmEmailDirection](m.Direction, pb.GtmEmailDirection_value),
			FromAddr:        m.From,
			ToAddrs:         m.To,
			CcAddrs:         m.Cc,
			Subject:         m.Subject,
			Snippet:         m.Snippet,
			BodyText:        m.BodyText,
			BodyTruncated:   m.BodyTruncated,
			BodyPurged:      m.BodyPurged,
			AutoReply:       m.AutoReply,
			SentAt:          timeOut(m.SentAt),
			IngestedVia:     enumOut[pb.GtmEmailIngestedVia](m.IngestedVia, pb.GtmEmailIngestedVia_value),
			Rfc822MessageId: m.RFC822MessageID,
		})
	}
	return out
}
