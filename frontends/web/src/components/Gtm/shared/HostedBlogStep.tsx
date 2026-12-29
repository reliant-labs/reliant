// Copyright (c) 2026 Reliant Labs

/**
 * A long post on a channel that publishes to the org's hosted blog: once it
 * is approved, a person presses Publish to blog (PublishItemToBlog), which
 * approves exactly this text. A post scheduled for later goes on the blog at
 * that time (held until then); anything else goes live now. A post on the
 * blog, or held for it, can be taken off (UnpublishItemFromBlog); when the
 * site could not be published without it, the step says it is still online.
 * Agents never press: a person's act only.
 */

import { create } from "@bufbuild/protobuf";
import { useQueryClient } from "@tanstack/react-query";
import { BookOpen, ExternalLink } from "lucide-react";
import { useContext } from "react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import { GetGtmBlogResponseSchema } from "@/gen/reliant/v1/gtm_blog_pb";
import { GtmItemStatus, GtmPublicationSource, GtmPublicationStatus, type GtmItem } from "@/gen/reliant/v1/gtm_pb";
import { gtmServiceKeys, useGetGtmBlog, usePublishItemToBlog, useUnpublishItemFromBlog } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath } from "@/lib/paths";

import { blogErrorText } from "../Settings/BlogSettings";
import { useGtmOrgId } from "./GtmShell";
import { ItemSavedContext } from "./itemSaved";
import { isUnfinished, stillOnBlog } from "./lifecycle";
import { PersonOnlyTag } from "./PersonAction";
import { formatWhen, OutboundLink } from "./ui";
import { useGtmWriteError } from "./writes";

/** What has to happen before publishing the blog again can work, by its last error. */
const SAVE_WHEN: Record<string, string> = {
  owner_email_required: "Once there is an address, press",
  hosting_held: "Once that is solved, press",
};

export function HostedBlogStep({ item }: { item: GtmItem }) {
  const orgId = useGtmOrgId();
  const blogQ = useGetGtmBlog({ orgId }, { enabled: !!orgId });
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const queryClient = useQueryClient();
  const publish = usePublishItemToBlog({ onSuccess: (res) => onSaved(res.item), onError });
  const unpublish = useUnpublishItemFromBlog({
    onSuccess: (res) => {
      onSaved(res.item);
      // The answer says whether the live site followed; the refetch may fail.
      queryClient.setQueryData(gtmServiceKeys.getGtmBlog({ orgId }), create(GetGtmBlogResponseSchema, { available: true, blog: res.blog }));
    },
    onError,
  });
  const blog = blogQ.data?.blog;
  const pub = item.latestPublication?.source === GtmPublicationSource.HOSTED_BLOG ? item.latestPublication : undefined;
  const live = pub?.status === GtmPublicationStatus.PUBLISHED;
  const held = pub?.status === GtmPublicationStatus.HELD;
  const approved = item.status === GtmItemStatus.APPROVED || item.status === GtmItemStatus.SCHEDULED;
  const later = item.scheduledAt !== undefined && Number(item.scheduledAt.seconds) * 1000 > Date.now();

  const online = stillOnBlog(item, blog);

  let body;
  if (!blogQ.data?.available) {
    body = <p className="text-ink-muted">Hosting a blog isn&apos;t available yet.</p>;
  } else if (!blog) {
    body = (
      <p className="text-ink-muted">
        Set the blog up first, in{" "}
        <Link href={gtmPath("settings")} className="font-medium text-ink underline underline-offset-2">
          GTM settings
        </Link>
        .
      </p>
    );
  } else if (live || held) {
    body = (
      <div className="flex flex-wrap items-center gap-2">
        {live && pub?.postUrl ? (
          <p className="text-ink">
            On the blog at{" "}
            <OutboundLink url={pub.postUrl} className="inline-flex items-center gap-1 underline underline-offset-2">
              {pub.postUrl.replace(/^https:\/\//, "")}
              <ExternalLink className="size-3 shrink-0" aria-hidden="true" />
            </OutboundLink>
          </p>
        ) : (
          <p className="text-ink" data-testid="gtm-blog-held">
            Goes on the blog {formatWhen(pub?.publishAt)}, as approved.
          </p>
        )}
        <Button variant="ghost" size="sm" loading={unpublish.isPending} onClick={() => unpublish.mutate({ orgId, id: item.id })}>
          {live ? "Take off the blog" : "Cancel"}
        </Button>
      </div>
    );
  } else if (!approved) {
    body = <p className="text-ink-muted">Once it is approved, publish it to the blog here.</p>;
  } else {
    body = (
      <>
        <p className="text-ink-muted">
          {online !== "no" && !later
            ? "Publish to blog puts this post back on the blog."
            : later
            ? `Approves this text now; it goes on the blog ${formatWhen(item.scheduledAt)}.`
            : `Puts this post on ${blog.url ? blog.url.replace(/^https:\/\//, "") : "the blog"} now.`}
        </p>
        {pub?.status === GtmPublicationStatus.NOT_PUBLISHED && pub.failureCode && (
          <p className="mt-2 text-ink-muted" role="status">
            The last press did not go live: {blogErrorText(pub.failureCode) || pub.failureCode}
            {pub.failureCode === "owner_email_required" && " Once there is an address, press again."}
          </p>
        )}
        <div className="mt-3">
          <Button
            variant="primary"
            size="sm"
            loading={publish.isPending}
            disabled={isUnfinished(item)}
            onClick={() => publish.mutate({ orgId, id: item.id, expectedRevision: item.revision })}
          >
            Publish to blog
          </Button>
        </div>
      </>
    );
  }
  return (
    <section aria-labelledby="gtm-blog-step" className="rounded-lg border border-border bg-surface-muted p-4" data-testid="gtm-blog-step">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <BookOpen className="size-4 text-ink-muted" aria-hidden="true" />
        <h3 id="gtm-blog-step" className="text-sm font-medium text-ink">
          Blog
        </h3>
        <PersonOnlyTag />
      </div>
      {online !== "no" && (
        <p className="mb-2 text-ink" role="status" data-testid="gtm-blog-still-online">
          <strong className="font-medium">{online === "yes" ? "This post is still online" : "This post may still be online"}</strong>
          {pub?.postUrl && (
            <>
              {" "}
              at{" "}
              <OutboundLink url={pub.postUrl} className="break-words underline underline-offset-2">
                {pub.postUrl.replace(/^https:\/\//, "")}
              </OutboundLink>
            </>
          )}
          , although it was taken off. {blogErrorText(blog?.lastPublishError ?? "")} {SAVE_WHEN[blog?.lastPublishError ?? ""] ?? "Press"} Save in{" "}
          <Link href={gtmPath("settings")} className="font-medium underline underline-offset-2">
            GTM settings
          </Link>
          , under Blog, to take it off the site. The Blog publisher workflow does that by itself, if somebody turned it on.
        </p>
      )}
      {body}
    </section>
  );
}
