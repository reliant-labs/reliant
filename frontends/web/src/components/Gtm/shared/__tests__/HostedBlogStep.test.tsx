// Copyright (c) 2026 Reliant Labs

/**
 * The hosted blog: a long post on a channel that publishes to the org's
 * blog gets a Publish to blog press in the item dialog (a person's), shows
 * where it is once on the blog and can be taken off; GTM settings › Blog sets
 * the blog up and links to the site's Domains page for a custom domain.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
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

  const url = "https://brave-otter.sites.reliantlabs.dev/launch-post/";
  const at = (minute: number) => timestampFromDate(new Date(Date.UTC(2026, 11, 27, 12, minute)));
  // Approved at revision 3, live at 4, taken off at 5, at 12:10.
  const takenOff = create(GtmItemSchema, {
    ...post, revision: 5, updatedAt: at(10),
    latestPublication: create(GtmPublicationSchema, {
      id: "pub-1", source: GtmPublicationSource.HOSTED_BLOG, status: GtmPublicationStatus.WITHDRAWN, postUrl: url, itemRevision: 3, publishedAt: at(0),
    }),
  });
  const behind = create(GtmBlogSchema, { ...blog, stale: true, lastPublishError: "owner_email_required", lastPublishedAt: at(0) });
  const step = async (item: typeof post, b: typeof blog) => {
    renderGtm(<ItemDialog item={item} onClose={() => {}} />, {
      ...reads(), "GtmService.GetItem": { response: { item } }, "GtmService.GetGtmBlog": { response: { available: true, blog: b } },
    });
    const el = await screen.findByTestId("gtm-blog-step");
    await within(el).findByRole("button", { name: "Publish to blog" });
    return el;
  };

  it("says at once that a post is still online when the site could not be published without it", async () => {
    const live = create(GtmItemSchema, {
      ...post, status: GtmItemStatus.PUBLISHED, publishedUrl: url, revision: 4, updatedAt: at(0),
      latestPublication: create(GtmPublicationSchema, { ...takenOff.latestPublication!, status: GtmPublicationStatus.PUBLISHED }),
    });
    let blogReads = 0;
    renderGtm(<ItemDialog item={live} onClose={() => {}} />, {
      ...reads(),
      "GtmService.GetItem": { response: { item: live } },
      // The first read is from before the press; later ones never answer.
      "GtmService.GetGtmBlog": () => (blogReads++ === 0 ? { available: true, blog } : new Promise(() => {})),
      "GtmService.UnpublishItemFromBlog": () => ({ item: takenOff, blog: behind }),
    });
    const el = await screen.findByTestId("gtm-blog-step");
    fireEvent.click(await within(el).findByRole("button", { name: "Take off the blog" }));
    const said = await within(el).findByTestId("gtm-blog-still-online");
    expect(said).toHaveTextContent(/This post is still online at brave-otter\.sites\.reliantlabs\.dev\/launch-post\//);
    expect(said).toHaveTextContent(/owner has no email address.*Once there is an address, press Save in GTM settings/);
    expect(within(said).getByRole("link", { name: "GTM settings" })).toHaveAttribute("href", "/gtm/settings");
    expect(el).toHaveTextContent("Publish to blog puts this post back on the blog.");
    expect(el).not.toHaveTextContent(/Puts this post on/);
  });

  it.each([
    ["the site was published without it", { ...blog, lastPublishedAt: at(11) }],
    ["the blog is behind for another post", { ...behind, lastPublishedAt: at(11) }],
  ])("says nothing of a post that is off: %s", async (_, b) => {
    const el = await step(takenOff, create(GtmBlogSchema, b));
    expect(within(el).queryByTestId("gtm-blog-still-online")).not.toBeInTheDocument();
    expect(el).toHaveTextContent(/Puts this post on brave-otter/);
  });

  it("says a post edited since may still be online: the blog can be behind for another one", async () => {
    const el = await step(create(GtmItemSchema, { ...takenOff, revision: 7, updatedAt: at(30) }), create(GtmBlogSchema, { ...behind, lastPublishedAt: at(20) }));
    expect(within(el).getByTestId("gtm-blog-still-online")).toHaveTextContent(/This post may still be online/);
  });

  it("says a post paused while it was live may still be online", async () => {
    // Approved at revision 3, live at 4, paused at 5, taken off at 6.
    const paused = create(GtmItemSchema, { ...takenOff, status: GtmItemStatus.PAUSED, revision: 6 });
    renderGtm(<ItemDialog item={paused} onClose={() => {}} />, {
      ...reads(), "GtmService.GetItem": { response: { item: paused } }, "GtmService.GetGtmBlog": { response: { available: true, blog: behind } },
    });
    const said = await screen.findByTestId("gtm-blog-still-online");
    expect(said).toHaveTextContent(/This post may still be online at brave-otter\.sites\.reliantlabs\.dev\/launch-post\/.*press Save in GTM settings/);
    expect(within(screen.getByTestId("gtm-blog-step")).queryByRole("button", { name: "Publish to blog" })).not.toBeInTheDocument();
  });

  it.each([
    ["hosting_held", /needs a plan.*Once that is solved, press Save/],
    ["publish_failed", /did not go live.*Press Save/],
  ])("says so for any other reason too: %s", async (code, says) => {
    const said = within(await step(takenOff, create(GtmBlogSchema, { ...behind, lastPublishError: code }))).getByTestId("gtm-blog-still-online");
    expect(said).toHaveTextContent(says);
    expect(said).not.toHaveTextContent(/email|address/);
  });

  it("says nothing of a post that is on the blog while the blog is behind", async () => {
    const live = create(GtmItemSchema, {
      ...takenOff, status: GtmItemStatus.PUBLISHED, latestPublication: { ...takenOff.latestPublication!, status: GtmPublicationStatus.PUBLISHED },
    });
    renderGtm(<ItemDialog item={live} onClose={() => {}} />, {
      ...reads(), "GtmService.GetItem": { response: { item: live } }, "GtmService.GetGtmBlog": { response: { available: true, blog: behind } },
    });
    const el = await screen.findByTestId("gtm-blog-step");
    await within(el).findByRole("button", { name: "Take off the blog" });
    expect(within(el).queryByTestId("gtm-blog-still-online")).not.toBeInTheDocument();
  });

  it("says nothing of a scheduled post that was cancelled before it went live", async () => {
    const el = await step(create(GtmItemSchema, { ...takenOff, revision: 3, latestPublication: { ...takenOff.latestPublication!, publishedAt: undefined } }), behind);
    expect(within(el).queryByTestId("gtm-blog-still-online")).not.toBeInTheDocument();
  });

  it("tells the person to press again for a post that did not go live", async () => {
    const refused = create(GtmItemSchema, {
      ...post, latestPublication: create(GtmPublicationSchema, { id: "pub-1", source: GtmPublicationSource.HOSTED_BLOG, status: GtmPublicationStatus.NOT_PUBLISHED, failureCode: "owner_email_required" }),
    });
    const el = await step(refused, behind);
    expect(el).toHaveTextContent(/did not go live: The organization's owner has no email address.*Once there is an address, press again/);
    expect(within(el).queryByTestId("gtm-blog-still-online")).not.toBeInTheDocument();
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
    ["owner_email_required", /owner has no email address.*a post taken off stays online.*press Save.*A post that did not go live needs Publish to blog again/, /plan|limits/],
    ["hosting_held", /needs a plan, or room under its hosting limits/, /email|press Save/],
    ["hosting_unavailable", /cannot host the blog right now/, /email|press Save/],
    ["publish_failed", /did not go live; the next one tries again/, /email|press Save/],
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
