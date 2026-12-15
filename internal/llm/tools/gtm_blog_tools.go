// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"time"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// run_gtm_blog_publisher: the hosted blog publisher's step. The blog
// publisher workflow (destination hosted) runs it as an invoke_tool node,
// with no model: it publishes the held posts whose scheduled time has come,
// each under the person's press that approved its exact text (released,
// never published, when the text changed since), publishes a stale blog
// again, and lists the approved posts waiting for a person's press, which
// the workflow then asks a person about in their Inbox. It publishes nothing
// a person did not approve. Like every GTM tool it acts as
// gtm.Actor{Kind: Agent} for the run's owner, in the run's org, is
// feature-gated behind GTM and server-placed.

const ToolRunGtmBlogPublisher = names.ToolRunGtmBlogPublisher

type RunGtmBlogPublisherParams struct{}

// RunGtmBlogPublisherPost is one post in run_gtm_blog_publisher's result.
type RunGtmBlogPublisherPost struct {
	ItemID      string `json:"item_id"`
	Title       string `json:"title"`
	Revision    int32  `json:"revision"`
	ScheduledAt string `json:"scheduled_at,omitempty"`
}

// RunGtmBlogPublisherOutput is run_gtm_blog_publisher's structured result:
// what the workflow's next node reads.
type RunGtmBlogPublisherOutput struct {
	// Published are the held posts that went live in this run.
	Published []RunGtmBlogPublisherPost `json:"published"`
	// Released are the held posts that did not, their text having changed
	// since the press.
	Released []RunGtmBlogPublisherPost `json:"released"`
	// Republished is true when the site was published again.
	Republished bool `json:"republished"`
	// PublishError is why a publish did not go live, as a fixed code.
	PublishError string `json:"publish_error"`
	// Ready are the approved posts waiting for a person's press.
	Ready []RunGtmBlogPublisherPost `json:"ready"`
	// URL is the blog's address ("" before it has one).
	URL string `json:"url"`
}

const runGtmBlogPublisherDescription = "Run the hosted blog publisher once: the blog publisher workflow's step, with no model. It publishes the held posts whose scheduled time has come (a person approved each, in GTM), publishes the blog again when it is behind, and lists the approved long posts on the blog's channel that wait for a person's Publish to blog press. It publishes nothing a person did not approve."

func blogPostsOut(in []gtm.BlogReadyPost) []RunGtmBlogPublisherPost {
	out := make([]RunGtmBlogPublisherPost, 0, len(in))
	for _, p := range in {
		o := RunGtmBlogPublisherPost{ItemID: p.ItemID, Title: p.Title, Revision: p.Revision}
		if p.ScheduledAt != nil {
			o.ScheduledAt = p.ScheduledAt.UTC().Format(time.RFC3339)
		}
		out = append(out, o)
	}
	return out
}

func runGtmBlogPublisher(ctx context.Context, svc GTMService, actor gtm.Actor, _ RunGtmBlogPublisherParams) ToolResponse {
	r, err := svc.RunBlogPublisher(ctx, actor)
	if err != nil {
		return gtmFailure(err, "GTM is not available for this run's organization.", true)
	}
	out := RunGtmBlogPublisherOutput{
		Published: blogPostsOut(r.Published), Released: blogPostsOut(r.Released), Republished: r.Republished,
		PublishError: r.PublishError, Ready: blogPostsOut(r.Ready), URL: r.URL,
	}
	b, err := json.Marshal(out)
	if err != nil {
		return NewTextErrorResponse("Could not encode the result: " + err.Error())
	}
	return WithResponseMetadata(NewTextResponse(string(b)), out)
}

func NewRunGtmBlogPublisherTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolRunGtmBlogPublisher, runGtmBlogPublisherDescription, runGtmBlogPublisher)
}

func (f *ToolsFactory) RunGtmBlogPublisher() Tool {
	return NewRunGtmBlogPublisherTool(f.store(), f.gtm())
}
