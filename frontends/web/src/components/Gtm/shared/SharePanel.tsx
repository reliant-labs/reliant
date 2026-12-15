// Copyright (c) 2026 Reliant Labs

/**
 * "Share by link": an item's share links (gtm_share.proto). A link shows the
 * item's title and text, as they were when the link was activated, to
 * whoever has its URL, on the org's share site; later edits do not reach it
 * until a person updates it. Opens are recorded (when, and a coarse client)
 * and the shared page says so.
 *
 * Everyone using this web app is a person, so the actions here are real:
 * "Create link" makes a link and activates it in one press; a DRAFT an
 * agent made waits here for a person to Activate it; Revoke ends one for
 * good. The URL exists only in the answer that made the link (the server
 * keeps only its hash), so it is shown once, to copy.
 *
 * Until share links are turned on for the server (no share origin) the
 * service answers Unavailable, and the panel says so instead of failing on
 * every press.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { Ban, Check, Copy, Link2, Play } from "lucide-react";
import { useState } from "react";

import Button from "@/components/forge-ui/button";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import Tag from "@/components/forge-ui/tag";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmShareLinkStatus, type GtmShareLink } from "@/gen/reliant/v1/gtm_share_pb";
import { useActivateShareLink, useCreateShareLink, useListShareLinks, useRevokeShareLink } from "@/hooks/gtm-service-hooks_gen";
import { toast } from "@/lib/toast-manager";

import { useGtmOrgId } from "./GtmShell";
import { reportGtmWriteError } from "./writes";

export const SHARE_LINKS_OFF = "Share links aren't turned on for this server yet.";

const isUnavailable = (error: unknown) => error instanceof ConnectError && error.code === Code.Unavailable;

function when(ts: { seconds: bigint } | undefined): string {
  if (!ts) return "";
  return new Date(Number(ts.seconds) * 1000).toLocaleDateString(undefined, { day: "numeric", month: "short" });
}

/** What a link's row says about its state. */
export function linkState(link: GtmShareLink, now = Date.now()): string {
  if (link.status === GtmShareLinkStatus.REVOKED) return "Revoked";
  if (link.status === GtmShareLinkStatus.DRAFT) return "Draft";
  if (link.expiresAt && Number(link.expiresAt.seconds) * 1000 <= now) return "Expired";
  return "Active";
}

/** How often a link was opened, in words. */
export function opensLabel(link: GtmShareLink): string {
  if (link.viewCount === 0) return link.status === GtmShareLinkStatus.ACTIVE ? "Not opened yet" : "";
  const times = link.viewCount === 1 ? "once" : `${link.viewCount} times`;
  const first = when(link.firstViewedAt);
  return first ? `Opened ${times}, first on ${first}` : `Opened ${times}`;
}

export function SharePanel({ itemId, itemTitle }: { itemId: string; itemTitle: string }) {
  const orgId = useGtmOrgId();
  const queryClient = useQueryClient();
  const linksQ = useListShareLinks({ orgId, itemId, pageSize: 50 }, { enabled: !!orgId });
  const create = useCreateShareLink();
  const [off, setOff] = useState(false);
  const [fresh, setFresh] = useState<string | null>(null);
  const links = linksQ.data?.links ?? [];

  async function createLink() {
    try {
      const res = await create.mutateAsync({ orgId, target: { case: "itemId", value: itemId }, activate: true });
      setFresh(res.link?.url ?? null);
    } catch (error) {
      if (isUnavailable(error)) setOff(true);
      else reportGtmWriteError(queryClient, error);
    }
  }

  return (
    <section aria-label="Share by link" data-testid="gtm-share-links">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-medium text-ink">Share by link</h3>
        <Button variant="ghost" size="xs" leftIcon={<Link2 />} onClick={() => void createLink()} loading={create.isPending} disabled={off} aria-label={`Create a share link to ${itemTitle}`}>
          Create link
        </Button>
      </div>
      <p className="mb-2 text-xs text-ink-muted">
        Anyone with the link can read this item's title and text as they are when the link is made; later edits don't change it. You can see when it's opened, and the page says so.
      </p>
      {off && (
        <p className="mb-2 text-xs text-ink-muted" data-testid="gtm-share-links-off">
          {SHARE_LINKS_OFF}
        </p>
      )}
      {fresh && <FreshLink url={fresh} onDone={() => setFresh(null)} />}
      {linksQ.isError ? (
        <p className="text-sm text-ink-muted">The links could not be listed.</p>
      ) : links.length === 0 ? (
        linksQ.isPending ? null : <p className="text-sm text-ink-muted">No links yet.</p>
      ) : (
        <ul className="divide-y divide-border-subtle">
          {links.map((l) => (
            <LinkRow key={l.id} link={l} onUnavailable={() => setOff(true)} />
          ))}
        </ul>
      )}
    </section>
  );
}

/** The URL of a link just made: shown once, to copy. */
function FreshLink({ url, onDone }: { url: string; onDone: () => void }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(url);
      setCopied(true);
    } catch {
      toast.warning("Couldn't copy the link. Select it and copy it by hand.");
    }
  }
  return (
    <div className="mb-3 rounded-lg border border-border bg-surface-sunken p-3" role="status" data-testid="gtm-share-link-fresh">
      <p className="mb-2 text-xs text-ink-muted">Copy this link now: it is shown only once.</p>
      <div className="flex flex-wrap items-center gap-2">
        <code className="min-w-0 flex-1 select-all break-all text-xs text-ink">{url}</code>
        <Button variant="outline" size="xs" leftIcon={copied ? <Check /> : <Copy />} onClick={() => void copy()}>
          {copied ? "Copied" : "Copy"}
        </Button>
        <Button variant="ghost" size="xs" onClick={onDone}>
          Done
        </Button>
      </div>
    </div>
  );
}

function LinkRow({ link, onUnavailable }: { link: GtmShareLink; onUnavailable: () => void }) {
  const orgId = useGtmOrgId();
  const queryClient = useQueryClient();
  const [revoking, setRevoking] = useState(false);
  const onError = (error: unknown) => (isUnavailable(error) ? onUnavailable() : reportGtmWriteError(queryClient, error));
  const activate = useActivateShareLink({ onError });
  const revoke = useRevokeShareLink({ onSuccess: () => setRevoking(false), onError: (e) => (setRevoking(false), onError(e)) });
  const state = linkState(link);
  const name = link.recipientLabel || link.label || (link.createdByKind === GtmActorKind.AGENT ? "Made by an agent" : "Link");
  const opens = opensLabel(link);

  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2" data-testid={`gtm-share-link-${link.id}`}>
      <div className="min-w-0 flex-1">
        <p className="truncate text-sm text-ink">{name}</p>
        <p className="text-xs text-ink-muted">
          {link.label && link.recipientLabel ? `${link.label} · ` : ""}
          {opens || (state === "Draft" ? "Shows nothing until activated" : "")}
        </p>
      </div>
      <Tag>{state}</Tag>
      {link.status === GtmShareLinkStatus.DRAFT && (
        <Button variant="outline" size="xs" leftIcon={<Play />} loading={activate.isPending} onClick={() => activate.mutate({ orgId, id: link.id, expectedRevision: link.revision })} aria-label={`Activate the link for ${name}`}>
          Activate
        </Button>
      )}
      {link.status !== GtmShareLinkStatus.REVOKED && (
        <Button variant="ghost" size="xs" leftIcon={<Ban />} onClick={() => setRevoking(true)} aria-label={`Revoke the link for ${name}`}>
          Revoke
        </Button>
      )}
      <ConfirmationDialog
        open={revoking}
        onCancel={() => setRevoking(false)}
        onConfirm={() => revoke.mutate({ orgId, id: link.id, expectedRevision: link.revision })}
        title="Revoke this link?"
        description="Anyone who opens it from now on sees that it is not available. This can't be undone; make a new link to share again."
        confirmLabel="Revoke"
        variant="danger"
        loading={revoke.isPending}
      />
    </li>
  );
}
