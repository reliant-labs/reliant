// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Settings › Blog: the org's hosted blog (GetGtmBlog / SaveGtmBlog).
 * Reliant renders the blog from the posts a person publishes to it and the
 * platform hosts it as a static site, on a platform address until an org
 * admin binds a custom domain to it on the site's Domains page (the existing
 * custom-domain flow; the link goes there).
 *
 * Setting the blog up names its title, description, author line and the
 * channel whose approved long posts are published to it; that channel then
 * publishes to the blog (INTEGRATED, hosted_blog). A person's act only.
 */

import { ExternalLink } from "lucide-react";
import { useEffect, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Link from "@/components/forge-ui/link";
import Textarea from "@/components/forge-ui/textarea";
import { consolePath } from "@/components/Forge/Console/paths";
import { GtmChannelMode, GtmChannelStatus } from "@/gen/reliant/v1/gtm_pb";
import { useGetGtmBlog, useListChannels, useSaveGtmBlog } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { HOSTED_BLOG } from "../shared/lifecycle";
import { PersonOnlyTag } from "../shared/PersonAction";
import { OutboundLink } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

/** A blog publish error code, in words. */
export function blogErrorText(code: string): string {
  switch (code) {
    case "":
      return "";
    case "hosting_held":
      return "The org's hosting did not take the blog: it needs a plan, or room under its hosting limits.";
    case "owner_email_required":
      return "The organization's owner has no email address on their account, and publishing needs one.";
    case "hosting_unavailable":
      return "The platform cannot host the blog right now.";
    case "render_failed":
      return "A post could not be rendered.";
    case "changed_since_approval":
      return "The post changed after it was pressed: press Publish to blog again.";
    case "unfinished_draft":
      return "The post still has review notes or a [FOUNDER] placeholder: edit them out, approve it and press Publish to blog again.";
    default:
      return "The last publish did not go live; the next one tries again.";
  }
}

export function BlogSettings() {
  const orgId = useGtmOrgId();
  const q = useGetGtmBlog({ orgId }, { enabled: !!orgId });
  const channels = useListChannels({ orgId }, { enabled: !!orgId });
  const blog = q.data?.blog;
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [author, setAuthor] = useState("");
  const [channelId, setChannelId] = useState("");
  const onError = useGtmWriteError();
  const save = useSaveGtmBlog({ onError });

  useEffect(() => {
    if (blog) {
      setTitle(blog.title);
      setDescription(blog.description);
      setAuthor(blog.author);
      setChannelId(blog.channelId);
    }
  }, [blog]);

  // The channels a blog can publish: active, and manual or already the blog's.
  const eligible = (channels.data?.channels ?? []).filter(
    (c) => c.status === GtmChannelStatus.ACTIVE && (c.mode === GtmChannelMode.MANUAL || c.integrationKind === HOSTED_BLOG),
  );
  useEffect(() => {
    if (!channelId && !blog && eligible.length > 0) {
      setChannelId((eligible.find((c) => c.key === "blog") ?? eligible[0]).id);
    }
  }, [channelId, blog, eligible]);

  if (q.isPending) return <p className="text-sm text-ink-muted">Loading…</p>;
  if (q.isError) return <p className="text-sm text-ink-muted">The blog could not be read.</p>;
  if (!q.data?.available) {
    return (
      <p className="text-sm text-ink-muted" data-testid="gtm-blog-unavailable">
        Hosting a blog isn&apos;t available yet. Publish posts through your own site instead (the blog publisher workflow can open pull requests on it).
      </p>
    );
  }

  const valid = title.trim() !== "" && channelId !== "";
  const error = blogErrorText(blog?.lastPublishError ?? "");
  return (
    <div className="space-y-4" data-testid="gtm-blog-settings">
      {blog && (
        <div className="space-y-1 text-sm">
          {blog.url ? (
            <p className="text-ink">
              Live at{" "}
              <OutboundLink url={blog.url} className="inline-flex items-center gap-1 font-medium underline underline-offset-2">
                {blog.url.replace(/^https:\/\//, "")}
                <ExternalLink className="size-3 shrink-0" aria-hidden="true" />
              </OutboundLink>
              {" · "}
              {blog.postCount} {blog.postCount === 1 ? "post" : "posts"}
            </p>
          ) : (
            <p className="text-ink-muted">The platform is giving the blog its address; this takes a minute after it is set up.</p>
          )}
          {blog.siteProject && (
            <p className="text-ink-muted">
              {blog.customDomain ? `Custom domain: ${blog.customDomain}. ` : "Want your own domain? "}
              An org admin binds one on the blog site&apos;s{" "}
              <Link href={consolePath(blog.siteProject, { kind: "domains" })} className="font-medium text-ink underline underline-offset-2">
                Domains page
              </Link>
              .
            </p>
          )}
          {(error || blog.stale) && (
            <p className="text-ink-muted" role="status" data-testid="gtm-blog-stale">
              {error || "The live blog is behind; the next publish brings it up to date."}
              {blog.lastPublishError === "owner_email_required" &&
                " Until there is one, the blog stays as it is, and a post taken off stays online. After that, press Save to bring the blog up to date. The Blog publisher workflow does that by itself, if somebody turned it on. A post that did not go live needs Publish to blog again."}
            </p>
          )}
        </div>
      )}
      <form
        className="grid gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (valid) save.mutate({ orgId, expectedRevision: blog?.revision ?? 0, title: title.trim(), description, author, channelId });
        }}
      >
        <label className="grid gap-1 text-sm">
          <span className="font-medium text-ink">Title</span>
          <Input value={title} maxLength={120} onChange={(e) => setTitle(e.target.value)} placeholder="Acme Notes" />
        </label>
        <label className="grid gap-1 text-sm">
          <span className="font-medium text-ink">Description</span>
          <Textarea value={description} maxLength={500} rows={2} onChange={(e) => setDescription(e.target.value)} placeholder="What the blog is about, in one line." />
        </label>
        <label className="grid gap-1 text-sm">
          <span className="font-medium text-ink">Author line</span>
          <Input value={author} maxLength={120} onChange={(e) => setAuthor(e.target.value)} placeholder="The Acme team" />
        </label>
        <label className="grid gap-1 text-sm">
          <span className="font-medium text-ink">Channel</span>
          <select
            className="h-9 rounded-md border border-border bg-surface px-2 text-sm text-ink"
            value={channelId}
            onChange={(e) => setChannelId(e.target.value)}
            data-testid="gtm-blog-channel"
          >
            {eligible.map((c) => (
              <option key={c.id} value={c.id}>
                {c.name}
              </option>
            ))}
          </select>
          <span className="text-meta text-ink-muted">Approved long posts on this channel can be published to the blog.</span>
        </label>
        <div className="flex items-center gap-2">
          <Button type="submit" variant={blog ? "outline" : "primary"} size="sm" disabled={!valid} loading={save.isPending}>
            {blog ? "Save" : "Set up the blog"}
          </Button>
          <PersonOnlyTag />
        </div>
      </form>
    </div>
  );
}
