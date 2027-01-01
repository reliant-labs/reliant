// Copyright (c) 2026 Reliant Labs

/**
 * What a PERSON may do to an item, by its status: the lifecycle on
 * GtmItemStatus (proto/reliant/v1/gtm.proto), which the service enforces and
 * these mirror so the pages offer only what it would accept.
 *
 *   - DRAFT or REVIEW → APPROVED;
 *   - APPROVED → SCHEDULED, for an item that is not email-type and has a date;
 *   - any status but SENT → PAUSED, and PAUSED → DRAFT;
 *   - APPROVED or SCHEDULED → PUBLISHED, for an item that is not email-type,
 *     posted by hand on a MANUAL channel: it records where it went out
 *     (published_url) in the same write. A short or long post on a channel
 *     with a compose network is posted on that network's compose page and
 *     recorded with RecordItemPublication (compose.ts);
 *   - a content edit of an APPROVED or SCHEDULED item returns it to REVIEW;
 *   - SENT is the email send path's alone, and a SENT item is read-only. An
 *     APPROVED email may also be opened in the person's own mail app
 *     (mailto.ts), sent there, and marked SENT (MarkItemEmailSent);
 *
 * Email-type means format EMAIL or COLD_OUTREACH: never SCHEDULED or
 * PUBLISHED. A HELD email (approval_hash set while it is not SENT: a send
 * whose outcome is unknown) is frozen: every edit is refused until a person
 * resolves the send (ResolveItemSend). Nothing here publishes or sends.
 */

import { timestampMs } from "@bufbuild/protobuf/wkt";

import type { GtmBlog } from "@/gen/reliant/v1/gtm_blog_pb";
import {
  GtmChannelMode,
  GtmItemFormat,
  GtmItemStatus,
  GtmPublicationSource,
  GtmPublicationStatus,
  type GtmChannel,
  type GtmItem,
} from "@/gen/reliant/v1/gtm_pb";

import { isComposeNetwork, type ComposeNetwork } from "./compose";
import { isEmailFormat, isManualChannel } from "./ui";

export const isEmailItem = (item: GtmItem) => isEmailFormat(item.format);

/** A send of this email started and its outcome is unknown: frozen until a person resolves it. */
export const isHeld = (item: GtmItem) => item.approvalHash !== "" && item.status !== GtmItemStatus.SENT;

const out = (item: GtmItem) => item.status === GtmItemStatus.SENT || item.status === GtmItemStatus.PUBLISHED;

export const canApprove = (item: GtmItem) => !isHeld(item) && (item.status === GtmItemStatus.DRAFT || item.status === GtmItemStatus.REVIEW);

/** It waits for review: a person may return it to DRAFT, saying what should change. */
export const canSendBack = (item: GtmItem) => !isHeld(item) && item.status === GtmItemStatus.REVIEW;

export const canSchedule = (item: GtmItem) => !isHeld(item) && !isEmailItem(item) && item.status === GtmItemStatus.APPROVED && item.scheduledAt !== undefined;

export const canPause = (item: GtmItem) => !isHeld(item) && item.status !== GtmItemStatus.SENT && item.status !== GtmItemStatus.PAUSED && item.status !== GtmItemStatus.PUBLISHED;

export const canResume = (item: GtmItem) => !isHeld(item) && item.status === GtmItemStatus.PAUSED;

/** Content (title, body, format, channel) and the date can change: anything not out and not held. */
export const canEdit = (item: GtmItem) => !isHeld(item) && !out(item);

/** A content edit here sends it back to review (it must be approved again). */
export const editReturnsToReview = (item: GtmItem) => item.status === GtmItemStatus.APPROVED || item.status === GtmItemStatus.SCHEDULED;

/**
 * Template text left in an item that is not out yet, for a person to delete
 * or fill (GtmItem.unfinished_markers: review notes, the investor update's
 * Sources section, a [FOUNDER] placeholder). While any is left the service
 * refuses to approve, schedule, send, share or publish it, and these pages
 * offer none of that.
 */
export const isUnfinished = (item: GtmItem) => !out(item) && item.unfinishedMarkers.length > 0;

/**
 * An approved email, not held, with recipients and a subject, and nothing
 * left to delete or fill: a person may open it in their own mail app, send
 * it there, and mark it sent (MarkItemEmailSent).
 */
export const canSendFromMailApp = (item: GtmItem) =>
  isEmailItem(item) && !isHeld(item) && !isUnfinished(item) && item.status === GtmItemStatus.APPROVED && item.emailTo.length > 0 && item.emailSubject.trim() !== "";

/** The manual channel's step applies: a non-email item on a MANUAL channel, not out yet. */
export const postsByHand = (item: GtmItem, channel: GtmChannel | undefined) => isManualChannel(channel) && !isEmailItem(item) && !out(item) && !isHeld(item);

/** It is approved, so a person who posted it by hand may record the URL and mark it PUBLISHED. */
export const canMarkPublished = (item: GtmItem, channel: GtmChannel | undefined) =>
  postsByHand(item, channel) && (item.status === GtmItemStatus.APPROVED || item.status === GtmItemStatus.SCHEDULED);

/**
 * The network whose compose page this post opens in: a short or long post,
 * posted by hand, on a channel with a compose network. null otherwise (the
 * plain manual step applies).
 */
export function composeNetworkFor(item: GtmItem, channel: GtmChannel | undefined): ComposeNetwork | null {
  if (!channel || !postsByHand(item, channel)) return null;
  if (item.format !== GtmItemFormat.SHORT_POST && item.format !== GtmItemFormat.LONG_POST) return null;
  return isComposeNetwork(channel.composeNetwork) ? channel.composeNetwork : null;
}

/** The integration kind of a channel that publishes to the org's hosted blog. */
export const HOSTED_BLOG = "hosted_blog";

/** The channel publishes to the org's hosted blog. */
export const isHostedBlogChannel = (channel: GtmChannel | undefined) => channel?.mode === GtmChannelMode.INTEGRATED && channel.integrationKind === HOSTED_BLOG;

/**
 * Whether a post taken off the hosted blog is still on the live site, because
 * the publish that should have removed it did not go live: the blog is behind,
 * and was last published before the take-off. That is the item's last write,
 * unless it was edited since: then a blog that is behind for another post
 * looks the same, hence "maybe".
 */
export function stillOnBlog(item: GtmItem, blog: GtmBlog | undefined): "yes" | "maybe" | "no" {
  const pub = item.latestPublication;
  if (pub?.source !== GtmPublicationSource.HOSTED_BLOG || pub.status !== GtmPublicationStatus.WITHDRAWN) return "no";
  if (!pub.publishedAt || !item.updatedAt || !blog?.stale) return "no";
  if (blog.lastPublishedAt && timestampMs(blog.lastPublishedAt) >= timestampMs(item.updatedAt)) return "no";
  // Going live and the take-off wrote the item once each.
  return item.revision === pub.itemRevision + 2 ? "yes" : "maybe";
}

/** The hosted blog's step applies: a long post on a channel that publishes to the blog. */
export const blogStepApplies = (item: GtmItem, channel: GtmChannel | undefined) => isHostedBlogChannel(channel) && item.format === GtmItemFormat.LONG_POST;
