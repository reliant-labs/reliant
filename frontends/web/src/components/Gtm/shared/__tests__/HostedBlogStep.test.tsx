// Copyright (c) 2026 Reliant Labs

/**
 * The hosted blog: a long post on a channel that publishes to the org's
 * blog gets a Publish to blog press in the item dialog (a person's), shows
 * where it is once on the blog and can be taken off; GTM settings › Blog sets
 * the blog up and links to the site's Domains page for a custom domain.
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmBlogSchema } from "@/gen/reliant/v1/gtm_blog_pb";
import {
  GtmChannelMode,
  GtmChannelSchema,
  GtmChannelStatus,
  GtmItemFormat,
  GtmItemSchema,
  GtmItemStatus,
  GtmPublicationSchema,
  GtmPublicationSource,
  GtmPublicationStatus,
} from "@/gen/reliant/v1/gtm_pb";

import { BlogSettings } from "../../Settings/BlogSettings";
import { ItemDialog } from "../ItemDialog";
import { blogStepApplies, isHostedBlogChannel } from "../lifecycle";
import { renderGtm, TEST_ORG } from "./gtmHarness";

const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const blogChannel = create(GtmChannelSchema, {
  id: "ch-blog", orgId: TEST_ORG, key: "blog", name: "Blog", mode: GtmChannelMode.INTEGRATED, integrationKind: "hosted_blog", status: GtmChannelStatus.ACTIVE,
});
const post = create(GtmItemSchema, {
  id: "item-1", orgId: TEST_ORG, format: GtmItemFormat.LONG_POST, channelId: "ch-blog", title: "Launch post",
  bodyMd: "We shipped it.", status: GtmItemStatus.APPROVED, revision: 3,
});
const blog = create(GtmBlogSchema, {
  id: "blog-1", title: "Acme Notes", channelId: "ch-blog", url: "https://brave-otter.sites.reliantlabs.dev",
  hostname: "brave-otter.sites.reliantlabs.dev", siteProject: "gtm-blog", postCount: 2, revision: 1,
});
const reads = (withBlog = true) => ({
  "GtmService.ListCampaigns": { response: { campaigns: [] } },
  "GtmService.ListChannels": { response: { channels: [blogChannel] } },
  "GtmService.ListAssets": { response: { assets: [] } },
  "GtmService.CheckClaims": { response: { findings: [] } },
  "GtmService.GetGtmBlog": { response: { available: true, blog: withBlog ? blog : undefined } },
});

describe("lifecycle", () => {
  it("applies the blog step to a long post on a hosted blog channel only", () => {
    expect(isHostedBlogChannel(blogChannel)).toBe(true);
    expect(isHostedBlogChannel(create(GtmChannelSchema, { ...blogChannel, mode: GtmChannelMode.MANUAL, integrationKind: "" }))).toBe(false);
    expect(blogStepApplies(post, blogChannel)).toBe(true);
    expect(blogStepApplies(create(GtmItemSchema, { ...post, format: GtmItemFormat.SHORT_POST }), blogChannel)).toBe(false);
  });
});

describe("HostedBlogStep", () => {
  it("says a blog cannot be hosted yet, without naming a deployment", async () => {
    renderGtm(<ItemDialog item={post} onClose={() => {}} />, { ...reads(), "GtmService.GetGtmBlog": { response: { available: false } } });
    const step = await screen.findByTestId("gtm-blog-step");
    expect(await within(step).findByText("Hosting a blog isn't available yet.")).toBeInTheDocument();
  });

  it("publishes an approved post with one press, on the revision on screen", async () => {
    const published = vi.fn(() => ({
      item: { ...post, status: GtmItemStatus.PUBLISHED, publishedUrl: "https://brave-otter.sites.reliantlabs.dev/launch-post/", revision: 4 },
      publication: create(GtmPublicationSchema, { id: "pub-1", source: GtmPublicationSource.HOSTED_BLOG, status: GtmPublicationStatus.PUBLISHED }),
      blog,
    }));
    renderGtm(<ItemDialog item={post} onClose={() => {}} />, { ...reads(), "GtmService.PublishItemToBlog": published });
    const step = await screen.findByTestId("gtm-blog-step");
    expect(within(step).getByText("Only a person")).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-manual-step")).not.toBeInTheDocument();
    fireEvent.click(await within(step).findByRole("button", { name: "Publish to blog" }));
    await waitFor(() => expect(published).toHaveBeenCalled());
    expect(published).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "item-1", expectedRevision: 3 }));
  });

  it("shows where a published post is, and takes it off the blog", async () => {
    const url = "https://brave-otter.sites.reliantlabs.dev/launch-post/";
    const live = create(GtmItemSchema, {
      ...post, status: GtmItemStatus.PUBLISHED, publishedUrl: url,
      latestPublication: create(GtmPublicationSchema, { id: "pub-1", source: GtmPublicationSource.HOSTED_BLOG, status: GtmPublicationStatus.PUBLISHED, postUrl: url }),
    });
    const unpublished = vi.fn(() => ({ item: { ...post, revision: 5 }, blog }));
    renderGtm(<ItemDialog item={live} onClose={() => {}} />, { ...reads(), "GtmService.GetItem": { response: { item: live } }, "GtmService.UnpublishItemFromBlog": unpublished });
    const step = await screen.findByTestId("gtm-blog-step");
    expect(await within(step).findByRole("link", { name: /brave-otter\.sites\.reliantlabs\.dev\/launch-post/ })).toHaveAttribute("href", url);
    fireEvent.click(within(step).getByRole("button", { name: "Take off the blog" }));
    await waitFor(() => expect(unpublished).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "item-1" })));
  });

  it("points to settings before the blog is set up", async () => {
    renderGtm(<ItemDialog item={post} onClose={() => {}} />, reads(false));
    const step = await screen.findByTestId("gtm-blog-step");
    expect(await within(step).findByRole("link", { name: "GTM settings" })).toHaveAttribute("href", "/gtm/settings");
    expect(within(step).queryByRole("button", { name: "Publish to blog" })).not.toBeInTheDocument();
  });
});

describe("BlogSettings", () => {
  it("shows the blog's address and links to its Domains page for a custom domain", async () => {
    renderGtm(<BlogSettings />, reads(), { path: "/gtm/settings" });
    const settings = await screen.findByTestId("gtm-blog-settings");
    expect(within(settings).getByRole("link", { name: /brave-otter\.sites\.reliantlabs\.dev/ })).toHaveAttribute("href", "https://brave-otter.sites.reliantlabs.dev");
    expect(within(settings).getByRole("link", { name: "Domains page" }).getAttribute("href")).toContain("gtm-blog");
    expect(within(settings).getByText(/2 posts/)).toBeInTheDocument();
  });

  it("sets the blog up on the blog channel, as a person", async () => {
    const saved = vi.fn(() => ({ blog }));
    renderGtm(<BlogSettings />, { ...reads(false), "GtmService.SaveGtmBlog": saved }, { path: "/gtm/settings" });
    const settings = await screen.findByTestId("gtm-blog-settings");
    fireEvent.change(within(settings).getByPlaceholderText("Acme Notes"), { target: { value: "Acme Notes" } });
    await waitFor(() => expect((within(settings).getByTestId("gtm-blog-channel") as HTMLSelectElement).value).toBe("ch-blog"));
    fireEvent.click(within(settings).getByRole("button", { name: "Set up the blog" }));
    await waitFor(() => expect(saved).toHaveBeenCalled());
    expect(saved).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, expectedRevision: 0, title: "Acme Notes", channelId: "ch-blog" }));
  });

  it.each([
    ["owner_email_required", /owner has no email address.*took a post off the blog, it is still online/, /plan|limits/],
    ["hosting_held", /needs a plan, or room under its hosting limits/, /email/],
    ["hosting_unavailable", /cannot host the blog right now/, /email/],
    ["publish_failed", /did not go live; the next one tries again/, /email/],
  ])("says why the last publish did not go live: %s", async (code, says, not) => {
    const refused = create(GtmBlogSchema, { ...blog, stale: true, lastPublishError: code });
    renderGtm(<BlogSettings />, { ...reads(), "GtmService.GetGtmBlog": { response: { available: true, blog: refused } } }, { path: "/gtm/settings" });
    const status = await screen.findByTestId("gtm-blog-stale");
    expect(status).toHaveTextContent(says);
    expect(status).not.toHaveTextContent(not);
  });

  it("says when the deployment cannot host a blog", async () => {
    renderGtm(<BlogSettings />, { ...reads(), "GtmService.GetGtmBlog": { response: { available: false } } }, { path: "/gtm/settings" });
    expect(await screen.findByTestId("gtm-blog-unavailable")).toHaveTextContent(/^Hosting a blog isn't available yet\. Publish posts through your own site instead/);
  });
});
