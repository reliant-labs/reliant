package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// blogOut is nil for nil (an org with no blog).
func blogOut(b *gtmsvc.Blog) *pb.GtmBlog {
	if b == nil {
		return nil
	}
	return &pb.GtmBlog{
		Id:               b.ID,
		Title:            b.Title,
		Description:      b.Description,
		Author:           b.Author,
		ChannelId:        b.ChannelID,
		Url:              b.URL,
		Hostname:         b.Hostname,
		CustomDomain:     b.CustomDomain,
		SiteProject:      b.SiteProject,
		LastPublishError: b.LastPublishError,
		LastPublishedAt:  optTimeOut(b.LastPublishedAt),
		PostCount:        b.PostCount,
		Stale:            b.Stale,
		Revision:         b.Revision,
	}
}
