// Copyright (c) 2026 Reliant Labs

/**
 * One post, email or video, opened from the calendar or a campaign's board:
 * its format and channel, its body, where and when it goes out, its
 * files, its claim-check findings, and what a person may do with it
 * (lifecycle.ts): approve, send back to draft (SendBack.tsx), schedule, pause
 * or resume, and edit. A sheet on a phone.
 *
 * The findings are computed live, by CheckClaims over the body (the edited
 * text while editing) against the org's facts: nothing stores them, so they
 * are never stale against a fact verified since.
 *
 * Nothing here publishes or sends, except a share link a person makes or
 * activates in "Share by link" (SharePanel), which shows the item's text to
 * whoever has its URL.
 *   - On a MANUAL channel a person posts by hand, then records where it went
 *     out and marks it PUBLISHED in one write (published_url).
 *   - A short or long post on a channel with a compose network (LinkedIn, X,
 *     Bluesky, Reddit, Hacker News) opens on that network's own compose page,
 *     prefilled (compose.ts); the person posts it there and pastes the post's
 *     link back, which records a publication and marks it PUBLISHED
 *     (RecordItemPublication).
 *   - An email (EMAIL or COLD_OUTREACH) shows its recipients and subject
 *     read-only and goes out through the agent, behind an approval card in
 *     the chat (EmailSendNote), or, once approved, from the person's own mail
 *     app: it opens there prefilled (mailto.ts), they send it, and mark it
 *     sent here (MarkItemEmailSent).
 *   - A HELD email (a send started, its outcome unknown) is frozen until a
 *     person resolves it: it went out (its Gmail id), or it did not (the hold
 *     is released) — ResolveItemSend.
 *   - An item a drafting template left review notes, a Sources section to
 *     delete or a [FOUNDER] placeholder in (GtmItem.unfinished_markers) says
 *     so at the top, naming each and where, and offers no approve, schedule,
 *     send or publish until a person edits them out (UnfinishedWarning): the
 *     service refuses each of those for it.
 * A SENT item is read-only. A sent email shows what came of it: its thread,
 * whether it needs a response, and "Check for replies" (Outcome.tsx).
 *
 * The dialog reads the item itself (GetItem, by id): a list row the caller
 * hands in is only a seed for the first paint. So after an edit, an approval
 * or a conflict's refetch the dialog shows the current content, status and
 * revision, and the next save goes on that revision, even once the item has
 * left the list it was opened from. A write's own answer counts too, so
 * nothing older shows for the round trip before the read catches up.
 *
 * An open edit is never thrown away by a change from elsewhere: the editor
 * keeps the person's text on the revision it started from and says the item
 * changed; its save then conflicts, and the conflict starts it again from the
 * current version.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { AlertTriangle, CalendarCheck, CheckCircle2, Copy, ExternalLink, Hand, Mail, MailCheck, Pause, Pencil, Play, Send } from "lucide-react";
import { useCallback, useContext, useEffect, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import Textarea from "@/components/forge-ui/textarea";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import {
  GtmChannelMode,
  GtmChannelStatus,
  GtmClaimFindingKind,
  GtmItemFormat,
  GtmItemStatus,
  GtmPublicationSource,
  GtmSendMethod,
  GtmUnfinishedMarkerKind,
  GtmUtmTagging,
  type GtmChannel,
  type GtmClaimFinding,
  type GtmItem,
  type GtmItemCaller,
  type GtmItemDraftedBy,
  type GtmUnfinishedMarker,
} from "@/gen/reliant/v1/gtm_pb";
import {
  useCheckClaims,
  useGetGtmSettings,
  useGetItem,
  useListCampaigns,
  useListChannels,
  useMarkItemEmailSent,
  useRecordItemPublication,
  useResolveItemSend,
  useUpdateItem,
} from "@/hooks/gtm-service-hooks_gen";
import { orgMembershipAvailable } from "@/services/controlPlane/members";

import { AssetPanel } from "./Assets";
import { DeckPreview } from "./DeckPreview";
import { DraftedBy } from "./DraftedBy";
import { useGtmOrgId } from "./GtmShell";
import { composeLabel, composeTarget, isComposeNetwork, isPostUrlFor, postHosts, type ComposeNetwork } from "./compose";
import { ItemAd } from "./AdCard";
import { HostedBlogStep } from "./HostedBlogStep";
import { ItemSavedContext } from "./itemSaved";
import {
  blogStepApplies,
  canApprove,
  canEdit,
  canMarkPublished,
  canPause,
  canResume,
  canSchedule,
  canSendFromMailApp,
  composeNetworkFor,
  editReturnsToReview,
  isEmailItem,
  isHeld,
  isUnfinished,
  postsByHand,
} from "./lifecycle";
import { type MailtoPart, mailtoTarget } from "./mailto";
import { ItemOutcome } from "./Outcome";
import { EmailSendNote, PersonActionButton, PersonActionDialog, PersonOnlyTag } from "./PersonAction";
import { AssignToMe, ItemReviewer, mayRelease } from "./Reviewer";
import { SendBack } from "./SendBack";
import { SharePanel } from "./SharePanel";
import { Fields, formatAndChannel, formatLabel, formatWhen, ITEM_FORMATS, ItemStatusBadge, OutboundLink } from "./ui";
import { isRevisionConflict, useGtmWriteError } from "./writes";

/**
 * `itemId` is the open item (null: closed); `item` is the caller's copy of
 * it, if it has one, shown until GetItem answers. A caller with only an item
 * (no id) passes `item` alone.
 */
export function ItemDialog({ itemId, item, onClose }: { itemId?: string | null; item?: GtmItem | null; onClose: () => void }) {
  const id = itemId ?? item?.id ?? null;
  if (!id) return null;
  return <LiveItemDialog key={id} id={id} seed={item?.id === id ? item : undefined} onClose={onClose} />;
}


/** The newest of the candidates, by revision; the first wins a tie. */
export function newestItem(...candidates: (GtmItem | undefined)[]): GtmItem | undefined {
  return candidates.reduce<GtmItem | undefined>((best, c) => (c && (!best || c.revision > best.revision) ? c : best), undefined);
}

/**
 * The newest of: what GetItem has now, what this dialog's last write
 * returned, and the caller's seed. A NotFound read wins over them all (the
 * item is gone); any other failed read is a sheet with Try again, or, over a
 * copy already on screen, a notice above it.
 */
function LiveItemDialog({ id, seed, onClose }: { id: string; seed: GtmItem | undefined; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const q = useGetItem({ orgId, id }, { enabled: !!orgId });
  const [saved, setSaved] = useState<GtmItem | undefined>(undefined);
  // Only this dialog's item: a write that answers another item is not this one's newest.
  const onSaved = useCallback((written: GtmItem | undefined) => written?.id === id && setSaved((cur) => newestItem(written, cur)), [id]);
  const notFound = q.isError && ConnectError.from(q.error).code === Code.NotFound;
  const item = newestItem(q.data?.item, saved, seed);
  if (notFound || !item) {
    const failed = q.isError && !notFound;
    return (
      <Modal open onClose={onClose} size="lg" sheetOnMobile title={notFound ? "Item not found" : failed ? "Couldn't load this item" : "Loading…"}>
        {notFound ? (
          <p className="text-sm text-ink-muted" data-testid="gtm-item-not-found">
            This item is no longer here. It may have been deleted.
          </p>
        ) : failed ? (
          <div className="space-y-3" data-testid="gtm-item-read-error">
            <p className="text-sm text-ink-muted">Something went wrong reading it.</p>
            <Button variant="secondary" size="sm" onClick={() => void q.refetch()} loading={q.isFetching}>
              Try again
            </Button>
          </div>
        ) : (
          <SkeletonLoader variant="card" count={1} />
        )}
      </Modal>
    );
  }
  return (
    <ItemSavedContext.Provider value={onSaved}>
      <OpenItemDialog item={item} caller={q.isSuccess && !q.isFetching && q.data?.item && q.data.item.revision >= item.revision ? q.data.caller : undefined} draftedBy={q.data?.draftedBy} readFailed={q.isError} onRetry={() => void q.refetch()} retrying={q.isFetching} onClose={onClose} />
    </ItemSavedContext.Provider>
  );
}

/** The org's channels, for an item's channel name and mode (one cached read shared by every GTM page). */
export function useGtmChannels(): GtmChannel[] {
  const orgId = useGtmOrgId();
  const q = useListChannels({ orgId }, { enabled: !!orgId, staleTime: 60_000 });
  return q.data?.channels ?? [];
}

const SELECT =
  "h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

function OpenItemDialog({
  item,
  caller,
  draftedBy,
  readFailed,
  onRetry,
  retrying,
  onClose,
}: {
  item: GtmItem;
  /** An unsent email, as this person stands to it. */
  caller: GtmItemCaller | undefined;
  /** The agent that drafted it; unset for a person's item. */
  draftedBy: GtmItemDraftedBy | undefined;
  readFailed: boolean;
  onRetry: () => void;
  retrying: boolean;
  onClose: () => void;
}) {
  const orgId = useGtmOrgId();
  const campaigns = useListCampaigns({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const channels = useGtmChannels();
  const channel = channels.find((c) => c.id === item.channelId);
  const campaign = campaigns.data?.campaigns.find((c) => c.id === item.campaignId);
  const isEmail = isEmailItem(item);
  // The revision the open editor edits (null: not editing). It follows the item only while the editor holds nothing
  // the person typed, or after a conflict; otherwise their text stays, on the revision it started from.
  const [base, setBase] = useState<GtmItem | null>(null);
  // Survives the send step unmounting while an edit awaits reapproval.
  const [sendRevision, setSendRevision] = useState<number | null>(null);
  const [dirty, setDirty] = useState(false);
  const [rebase, setRebase] = useState(false);
  const editing = base !== null;
  // The body being edited, for the live claim check; null when not editing.
  const [draftBody, setDraftBody] = useState<string | null>(null);
  const checked = useDebounced(editing && draftBody !== null ? draftBody : item.bodyMd, 600);
  const stopEditing = () => {
    setBase(null);
    setDirty(false);
    setRebase(false);
    setDraftBody(null);
  };
  const moved = base !== null && base.revision !== item.revision;
  useEffect(() => {
    if (moved && (!dirty || rebase)) {
      setBase(item);
      setRebase(false);
    }
  }, [moved, dirty, rebase, item]);

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      sheetOnMobile
      title={item.title}
      description={
        <span className="inline-flex flex-wrap items-center gap-2">
          <ItemStatusBadge status={item.status} />
          {isHeld(item) && <Tag>Send in doubt</Tag>}
          <span>{formatAndChannel(item.format, channel)}</span>
        </span>
      }
    >
      <div className="space-y-5 text-sm" data-testid="gtm-item-dialog">
        {readFailed && (
          <p className="flex flex-wrap items-center gap-2 rounded-lg border border-warning/40 bg-warning-surface px-3 py-2 text-warning-ink" role="status" data-testid="gtm-item-read-failed">
            <AlertTriangle className="size-4 shrink-0" aria-hidden="true" />
            Couldn't read the latest version of this item; what you see may be out of date.
            <Button variant="ghost" size="xs" onClick={onRetry} loading={retrying}>
              Try again
            </Button>
          </p>
        )}
        {isHeld(item) && <HeldSend item={item} />}
        {item.sentNote && (
          <p className="rounded-lg border border-warning-border bg-warning-surface px-3 py-2 text-warning-ink" role="status" data-testid="gtm-item-sent-note">
            {item.sentNote}
          </p>
        )}
        {isUnfinished(item) && <UnfinishedWarning item={item} />}

        <Fields
          columns={2}
          fields={[
            { label: "Format", value: formatLabel(item.format) },
            { label: "Channel", value: channel ? <ChannelValue channel={channel} /> : item.channelId ? "…" : "None yet" },
            { label: "Goes out", value: formatWhen(item.scheduledAt) },
            { label: "Campaign", value: campaign?.name ?? (item.campaignId ? "…" : "None") },
            ...(draftedBy ? [{ label: "Drafted by", value: <DraftedBy by={draftedBy} /> }] : []),
            ...(orgMembershipAvailable ? [{ label: "Reviewer", value: <ItemReviewer item={item} disabled={editing} /> }] : []),
            ...(isEmail ? [{ label: "To", value: item.emailTo.length ? item.emailTo.join(", ") : "No recipients yet" }] : []),
            ...(isEmail ? [{ label: "Subject", value: item.emailSubject || "No subject yet" }] : []),
            ...(caller && canEdit(item) && mayRelease(item, caller) ? [{ label: "Sends from", value: caller.sendsFrom || caller.sendsFromProblem }] : []),
            ...(item.sentBy ? [{ label: "Sent by", value: item.sentBy }] : []),
            ...(item.sentFrom ? [{ label: "Sent from", value: item.sentFrom }] : []),
            ...(item.publishedUrl
              ? [
                  {
                    label: "Went out at",
                    value: (
                      <OutboundLink url={item.publishedUrl} className="inline-flex items-center gap-1 break-all underline underline-offset-2">
                        {item.publishedUrl.replace(/^https?:\/\//, "")}
                        <ExternalLink className="size-3 shrink-0" aria-hidden="true" />
                      </OutboundLink>
                    ),
                  },
                ]
              : []),
          ]}
        />

        {blogStepApplies(item, channel) && <HostedBlogStep item={item} />}

        {item.format === GtmItemFormat.AD && <ItemAd itemId={item.id} />}

        {postsByHand(item, channel) &&
          channel &&
          (composeNetworkFor(item, channel) ? (
            <ComposePostStep item={item} channel={channel} network={composeNetworkFor(item, channel)!} />
          ) : (
            <ManualPostStep item={item} channel={channel} />
          ))}

        {caller && canEdit(item) && !editing && !mayRelease(item, caller) && <AssignToMe item={item} caller={caller} />}

        {canSendFromMailApp(item) && mayRelease(item, caller) && <MailAppSendStep item={item} sendRevision={sendRevision} setSendRevision={setSendRevision} />}

        {isEmail && item.status === GtmItemStatus.SENT && <ItemOutcome item={item} />}

        <section aria-labelledby="gtm-item-body">
          <div className="mb-2 flex items-center justify-between gap-2">
            <h3 id="gtm-item-body" className="text-sm font-medium text-ink">
              {isEmail ? "Email body" : "Draft"}
            </h3>
            {canEdit(item) && !editing && (
              <Button variant="ghost" size="xs" leftIcon={<Pencil />} onClick={() => setBase(item)}>
                Edit
              </Button>
            )}
          </div>
          {base ? (
            <>
              {/* Only over typing kept: a clean editor follows the new revision at once (the effect above), with no flash. */}
              {moved && dirty && !rebase && (
                <p className="mb-2 flex flex-wrap items-center gap-2 rounded-lg border border-border bg-surface-muted px-3 py-2 text-ink-muted" role="status" data-testid="gtm-item-edit-moved">
                  Changed since you opened it: reload to see the latest. Saving as it is will be refused.
                  <Button variant="ghost" size="xs" onClick={() => setRebase(true)}>
                    Reload
                  </Button>
                </p>
              )}
              {/* Keyed on the revision it edits: it starts again from the current version only when `base` moves (above). */}
              <ItemEditor
                key={`${base.id}@${base.revision}`}
                item={base}
                channels={channels}
                onBodyChange={setDraftBody}
                onDirtyChange={setDirty}
                onConflict={() => setRebase(true)}
                onDone={stopEditing}
              />
            </>
          ) : (
            <div className="max-h-72 overflow-auto whitespace-pre-wrap rounded-lg border border-border bg-surface-sunken p-3 text-sm text-ink">
              {item.bodyMd || "Empty."}
            </div>
          )}
        </section>

        {!editing && <ItemLinks item={item} />}
        {item.format === GtmItemFormat.DECK && <DeckPreview orgId={orgId} title={item.title} bodyMd={checked} />}

        <AssetPanel owner={{ itemId: item.id }} />

        <SharePanel itemId={item.id} itemTitle={item.title} />

        <ClaimCheck orgId={orgId} text={checked} />

        {isEmail && item.status !== GtmItemStatus.SENT && <EmailSendNote />}

        {!editing && <ItemActions item={item} mayApprove={mayRelease(item, caller)} />}
      </div>
    </Modal>
  );
}

/**
 * The edit form, on one revision of the item: it sends only the fields that
 * changed, against that revision. The parent remounts it when the revision it
 * edits moves (never under the person's typing), and hears whether it holds
 * edits and when a save conflicted.
 */
function ItemEditor({
  item,
  channels,
  onBodyChange,
  onDirtyChange,
  onConflict,
  onDone,
}: {
  item: GtmItem;
  channels: GtmChannel[];
  onBodyChange: (body: string) => void;
  onDirtyChange: (dirty: boolean) => void;
  onConflict: () => void;
  onDone: () => void;
}) {
  const orgId = useGtmOrgId();
  const [title, setTitle] = useState(item.title);
  const [body, setBody] = useState(item.bodyMd);
  const [format, setFormat] = useState<GtmItemFormat>(item.format);
  const [channelId, setChannelId] = useState(item.channelId);
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const save = useUpdateItem({
    onSuccess: (res) => {
      onSaved(res.item);
      onDone();
    },
    onError: (e) => {
      if (isRevisionConflict(e)) onConflict();
      onError(e);
    },
  });
  const dirty = title !== item.title || body !== item.bodyMd || format !== item.format || channelId !== item.channelId;
  useEffect(() => onBodyChange(body), [body, onBodyChange]);
  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange]);

  return (
    <div className="space-y-3" data-testid="gtm-item-edit">
      {editReturnsToReview(item) && (
        <p className="rounded-lg border border-border bg-surface-muted px-3 py-2 text-ink-muted" data-testid="gtm-item-edit-review-note">
          This item is approved. Saving an edit sends it back to review: it needs approving again.
        </p>
      )}
      <Input aria-label="Title" value={title} onChange={(e) => setTitle(e.target.value)} />
      <div className="grid gap-3 sm:grid-cols-2">
        <select aria-label="Format" className={SELECT} value={format} onChange={(e) => setFormat(Number(e.target.value) as GtmItemFormat)}>
          {ITEM_FORMATS.map((f) => (
            <option key={f} value={f}>
              {formatLabel(f)}
            </option>
          ))}
        </select>
        <select aria-label="Channel" className={SELECT} value={channelId} onChange={(e) => setChannelId(e.target.value)}>
          <option value="">No channel yet</option>
          {pickableChannels(channels, item.channelId).map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      </div>
      <Textarea aria-label="Body" value={body} onChange={(e) => setBody(e.target.value)} rows={10} resize="vertical" />
      <div className="flex justify-end gap-2">
        <Button variant="secondary" size="sm" onClick={onDone} disabled={save.isPending}>
          Cancel
        </Button>
        <Button
          variant="primary"
          size="sm"
          loading={save.isPending}
          disabled={title.trim() === ""}
          onClick={() =>
            save.mutate({
              orgId,
              id: item.id,
              expectedRevision: item.revision,
              ...(title !== item.title ? { title: title.trim() } : {}),
              ...(body !== item.bodyMd ? { bodyMd: body } : {}),
              ...(format !== item.format ? { format } : {}),
              ...(channelId !== item.channelId ? { channelId } : {}),
            })
          }
        >
          Save
        </Button>
      </div>
    </div>
  );
}

/** The channels an item may move to: none archived, except the one it is already on. */
export function pickableChannels(channels: GtmChannel[], currentId: string): GtmChannel[] {
  return channels.filter((c) => c.status !== GtmChannelStatus.ARCHIVED || c.id === currentId);
}

function ChannelValue({ channel }: { channel: GtmChannel }) {
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      {channel.name}
      <Tag>{channel.mode === GtmChannelMode.MANUAL ? "Manual" : "Integrated"}</Tag>
    </span>
  );
}

/**
 * The manual channel's step: post it by hand, then record where it went out.
 * Before approval it only says what will happen; once approved, a person
 * pastes the URL and marks it PUBLISHED in one UpdateItem.
 */
function ManualPostStep({ item, channel }: { item: GtmItem; channel: GtmChannel }) {
  const orgId = useGtmOrgId();
  const [url, setUrl] = useState("");
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const publish = useUpdateItem({ onSuccess: (res) => onSaved(res.item), onError });
  const valid = /^https?:\/\/\S+$/.test(url.trim());
  return (
    <section aria-labelledby="gtm-manual-step" className="rounded-lg border border-border bg-surface-muted p-4" data-testid="gtm-manual-step">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <Hand className="size-4 text-ink-muted" aria-hidden="true" />
        <h3 id="gtm-manual-step" className="text-sm font-medium text-ink">
          Post by hand on {channel.name}
        </h3>
        <PersonOnlyTag />
      </div>
      {channel.manualInstructionsMd && <p className="whitespace-pre-wrap text-ink-muted">{channel.manualInstructionsMd}</p>}
      {isUnfinished(item) ? (
        <p className="mt-2 text-ink-muted" data-testid="gtm-manual-unfinished">
          Edit out the review notes and placeholders above first; then post it and record where it went out.
        </p>
      ) : canMarkPublished(item, channel) ? (
        <form
          className="mt-3 flex flex-col gap-2 sm:flex-row sm:items-center"
          onSubmit={(e) => {
            e.preventDefault();
            if (valid) publish.mutate({ orgId, id: item.id, expectedRevision: item.revision, status: GtmItemStatus.PUBLISHED, publishedUrl: url.trim() });
          }}
        >
          <label htmlFor="gtm-published-url" className="sr-only">
            Where it went out
          </label>
          <Input
            id="gtm-published-url"
            type="url"
            inputMode="url"
            placeholder={`https://… (the ${channel.name} post)`}
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            className="sm:flex-1"
          />
          <Button type="submit" variant="primary" size="sm" disabled={!valid} loading={publish.isPending}>
            Mark published
          </Button>
        </form>
      ) : (
        <p className="mt-2 text-ink-muted">Once it is approved, post it and paste the URL here to mark it published.</p>
      )}
    </section>
  );
}

/**
 * A post on a channel with a compose network: once approved, a person opens
 * the network's own compose page with the text filled in (a new tab), posts
 * it there, and pastes the post's link back. That one write records the
 * publication and marks the item PUBLISHED (RecordItemPublication). A post
 * over the network's documented limit is warned about, never cut; Copy text
 * covers a page that drops the prefill.
 */
function ComposePostStep({ item, channel, network }: { item: GtmItem; channel: GtmChannel; network: ComposeNetwork }) {
  const orgId = useGtmOrgId();
  const [url, setUrl] = useState("");
  const [copied, setCopied] = useState(false);
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const record = useRecordItemPublication({ onSuccess: (res) => onSaved(res.item), onError });
  const label = composeLabel(network);
  const target = composeTarget(network, { title: item.title, body: item.bodyMd });
  const typed = url.trim();
  const valid = isPostUrlFor(network, typed);
  const copy = () =>
    void navigator.clipboard?.writeText(target?.text ?? "").then(
      () => setCopied(true),
      () => setCopied(false),
    );
  return (
    <section aria-labelledby="gtm-compose-step" className="rounded-lg border border-border bg-surface-muted p-4" data-testid="gtm-compose-step">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <Send className="size-4 text-ink-muted" aria-hidden="true" />
        <h3 id="gtm-compose-step" className="text-sm font-medium text-ink">
          Post on {label}
        </h3>
        <PersonOnlyTag />
      </div>
      {isUnfinished(item) ? (
        // Never handed to the network with a template's notes or placeholders in it: nothing to open or copy.
        <p className="text-ink-muted" data-testid="gtm-compose-unfinished">
          Edit out the review notes and placeholders above first; then it opens on {label}.
        </p>
      ) : !canMarkPublished(item, channel) || !target ? (
        <p className="text-ink-muted">Once it is approved, open it on {label}, post it there, and paste the post&apos;s link here.</p>
      ) : (
        <>
          <p className="text-ink-muted">
            Opens {label}&apos;s own compose page with this post filled in. Post it there, then paste the post&apos;s link here. Nothing is posted from
            Reliant.
          </p>
          {target.warnings.length > 0 && (
            <ul className="mt-3 space-y-1 rounded-lg border border-warning/40 bg-warning-surface px-3 py-2 text-warning-ink" role="status" data-testid="gtm-compose-warnings">
              {target.warnings.map((w) => (
                <li key={w} className="flex items-start gap-2">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                  {w}
                </li>
              ))}
            </ul>
          )}
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Button variant="primary" size="sm" href={target.url} target="_blank" rel="noopener noreferrer" rightIcon={<ExternalLink />}>
              Open in {label}
            </Button>
            <Button variant="ghost" size="sm" leftIcon={<Copy />} onClick={copy}>
              {copied ? "Copied" : "Copy text"}
            </Button>
            {target.length && (
              <span className="text-meta text-ink-muted" data-testid="gtm-compose-length">
                About {target.length.count} of {target.length.limit} {target.length.unit}
              </span>
            )}
          </div>
          <form
            className="mt-3 flex flex-col gap-2 sm:flex-row sm:items-center"
            onSubmit={(e) => {
              e.preventDefault();
              if (valid) record.mutate({ orgId, id: item.id, channelId: channel.id, postUrl: typed, expectedRevision: item.revision });
            }}
          >
            <label htmlFor="gtm-compose-url" className="sr-only">
              The post&apos;s link on {label}
            </label>
            <Input
              id="gtm-compose-url"
              type="url"
              inputMode="url"
              placeholder={`https://… (the post on ${label})`}
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              className="sm:flex-1"
            />
            <Button type="submit" variant="outline" size="sm" disabled={!valid} loading={record.isPending}>
              Record as published
            </Button>
          </form>
          {typed !== "" && !valid && (
            <p className="mt-2 text-ink-muted" data-testid="gtm-compose-url-hint">
              Paste the https link to the post on {postHosts(network)}.
            </p>
          )}
        </>
      )}
    </section>
  );
}

/**
 * An approved email, sent from the person's own mail app: Open in mail app
 * hands their mail client a mailto: link with the recipients, subject and
 * body filled in (mailto.ts; a part too long for a link is left out, named,
 * with a Copy control to paste it in). They send it there, then confirm "I sent it",
 * which marks it SENT (MarkItemEmailSent) at the revision they opened.
 * Nothing is sent from Reliant, and replies to it are not tracked.
 */
function MailAppSendStep({ item, sendRevision, setSendRevision }: {
  item: GtmItem;
  sendRevision: number | null;
  setSendRevision: (revision: number) => void;
}) {
  const orgId = useGtmOrgId();
  const [confirming, setConfirming] = useState(false);
  const sendChanged = sendRevision !== null && sendRevision !== item.revision;
  const [copied, setCopied] = useState<MailtoPart | null>(null);
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const mark = useMarkItemEmailSent({
    onSuccess: (res) => {
      onSaved(res.item);
      setConfirming(false);
    },
    onError: (e) => (setConfirming(false), onError(e)),
  });
  const target = mailtoTarget({ to: item.emailTo, subject: item.emailSubject, body: item.bodyMd });
  const copy = (part: MailtoPart) => {
    setSendRevision(item.revision);
    void navigator.clipboard?.writeText(part === "body" ? target.body : part === "subject" ? target.subject : target.recipients).then(
      () => setCopied(part),
      () => setCopied(null),
    );
  };
  // Copy body always; the subject and recipients when the link left them out.
  const copyable: MailtoPart[] = ["body", ...target.omitted.filter((p) => p !== "body")];
  return (
    <section aria-labelledby="gtm-mail-app-step" className="rounded-lg border border-border bg-surface-muted p-4" data-testid="gtm-mail-app-step">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <Mail className="size-4 text-ink-muted" aria-hidden="true" />
        <h3 id="gtm-mail-app-step" className="text-sm font-medium text-ink">
          Send from your mail app
        </h3>
        <PersonOnlyTag />
      </div>
      <p className="text-ink-muted">
        Opens your own mail app with these recipients, this subject and this body. Send it there, then mark it sent here. Nothing is sent from
        Reliant, and replies to it are not tracked.
      </p>
      {target.omitted.length > 0 && (
        <p className="mt-3 flex items-start gap-2 rounded-lg border border-warning/40 bg-warning-surface px-3 py-2 text-warning-ink" role="status" data-testid="gtm-mail-app-no-body">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
          {mailtoOmittedNote(target.omitted)}
        </p>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <Button variant="primary" size="sm" href={target.url} rightIcon={<ExternalLink />} onClick={() => setSendRevision(item.revision)}>
          Open in mail app
        </Button>
        {copyable.map((part) => (
          <Button key={part} variant="ghost" size="sm" leftIcon={<Copy />} onClick={() => copy(part)}>
            {copied === part ? "Copied" : `Copy ${part}`}
          </Button>
        ))}
        {!confirming && (
          <Button variant="outline" size="sm" leftIcon={<MailCheck />} disabled={sendChanged} onClick={() => {
            setSendRevision(sendRevision ?? item.revision);
            setConfirming(true);
          }}>
            Mark as sent
          </Button>
        )}
      </div>
      {sendChanged && (
        <p className="mt-3 text-ink-muted" role="status">
          This email changed. Open it in your mail app again or copy the updated text before marking it sent.
        </p>
      )}
      {confirming && (
        <div className="mt-3 flex flex-wrap items-center gap-2" role="group" aria-label="Confirm it was sent" data-testid="gtm-mail-app-confirm">
          <p className="text-ink">Did you send it? It becomes Sent: its follow-ups fall due and its contact moves to Sent.</p>
          <Button
            variant="secondary"
            size="sm"
            loading={mark.isPending}
            disabled={sendChanged || sendRevision === null}
            onClick={() => {
              if (sendRevision !== null && !sendChanged) mark.mutate({ orgId, id: item.id, expectedRevision: sendRevision });
            }}
          >
            I sent it
          </Button>
          <Button variant="ghost" size="sm" onClick={() => setConfirming(false)} disabled={mark.isPending}>
            Cancel
          </Button>
        </div>
      )}
    </section>
  );
}

/** Which parts a mail link left out, and what to do: e.g. "…opens without its subject and body. Copy each and paste it in." */
function mailtoOmittedNote(omitted: MailtoPart[]): string {
  const parts = [...omitted].reverse();
  const list = parts.length > 1 ? `${parts.slice(0, -1).join(", ")} and ${parts[parts.length - 1]}` : parts[0];
  return `This email is too long for a mail link: it opens without its ${list}. Copy ${parts.length > 1 ? "each" : "it"} below and paste it in.`;
}

/** Where a PUBLISHED item went out, in words: its network's compose page, or outside GTM. */
function publishedNote(item: GtmItem): string {
  const pub = item.latestPublication;
  if (pub?.source === GtmPublicationSource.COMPOSE && isComposeNetwork(pub.integrationKind)) {
    return `Published on ${composeLabel(pub.integrationKind)} from its compose page.`;
  }
  if (pub?.source === GtmPublicationSource.HOSTED_BLOG) {
    return "Published on the org's blog.";
  }
  return "Published outside GTM.";
}

/**
 * A HELD email: its send started and its outcome is unknown. A person checks
 * the sent mail in Gmail and resolves it: it went out (paste its Gmail
 * message id: the item becomes SENT) or it did not (the hold is released and
 * it stays APPROVED, to be sent again through the agent). A release the
 * service refuses because the send may still be in flight says so: wait a
 * few minutes and check again.
 */
function HeldSend({ item }: { item: GtmItem }) {
  const orgId = useGtmOrgId();
  const [choice, setChoice] = useState<"sent" | "not-sent" | null>(null);
  const [gmailId, setGmailId] = useState("");
  const [refusal, setRefusal] = useState<string | null>(null);
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const resolve = useResolveItemSend({
    onSuccess: (res) => {
      onSaved(res.item);
      setChoice(null);
    },
    onError: (error) => {
      // A refusal (the send may still be in flight, the item moved) stays in the dialog, in the server's words.
      const message = error.code === Code.FailedPrecondition ? error.rawMessage : null;
      if (message) setRefusal(message.charAt(0).toUpperCase() + message.slice(1));
      else {
        setChoice(null);
        onError(error);
      }
    },
  });
  const close = () => {
    setChoice(null);
    setRefusal(null);
    setGmailId("");
  };
  const confirm = () =>
    resolve.mutate({ orgId, id: item.id, approvalHash: item.approvalHash, ...(choice === "sent" ? { gmailMessageId: gmailId.trim() } : {}) });

  return (
    <section aria-labelledby="gtm-held" className="rounded-lg border border-warning/40 bg-warning-surface p-4" data-testid="gtm-held-send">
      <div className="mb-1 flex items-center gap-2">
        <AlertTriangle className="size-4 text-warning-ink" aria-hidden="true" />
        <h3 id="gtm-held" className="text-sm font-medium text-ink">
          Send in doubt
        </h3>
        <PersonOnlyTag />
      </div>
      <p className="text-ink-muted">
        A send of this email started and was not recorded. Check the sent mail in Gmail, then say what happened. Until then the email cannot be
        changed or sent again.
      </p>
      <div className="mt-3 flex flex-wrap gap-2">
        <Button variant="outline" size="sm" onClick={() => setChoice("sent")}>
          It went out
        </Button>
        <Button variant="outline" size="sm" onClick={() => setChoice("not-sent")}>
          It did not go out
        </Button>
      </div>
      <Modal
        open={choice !== null}
        onClose={close}
        size="sm"
        sheetOnMobile
        title={choice === "sent" ? "It went out" : "It did not go out"}
        description={item.title}
        footer={
          <div className="flex w-full justify-end gap-2">
            <Button variant="secondary" size="sm" onClick={close} disabled={resolve.isPending}>
              Cancel
            </Button>
            <Button variant="primary" size="sm" onClick={confirm} loading={resolve.isPending} disabled={choice === "sent" && gmailId.trim() === ""}>
              {choice === "sent" ? "Record as sent" : "Release the hold"}
            </Button>
          </div>
        }
      >
        <div className="space-y-3 text-sm" data-testid="gtm-resolve-send">
          {choice === "sent" ? (
            <>
              <p className="text-ink">You found the email in Gmail&apos;s sent mail. Its message id records it as sent, by you.</p>
              <label htmlFor="gtm-gmail-id" className="block font-medium text-ink">
                Gmail message id
              </label>
              <Input id="gtm-gmail-id" value={gmailId} onChange={(e) => setGmailId(e.target.value)} placeholder="18c2…" />
            </>
          ) : (
            <p className="text-ink">
              You checked Gmail&apos;s sent mail and it is not there. The hold is released and the email stays approved, to be sent again through the
              agent.
            </p>
          )}
          {refusal && (
            <p className="rounded-md border border-border bg-surface-muted px-3 py-2 text-ink" role="alert" data-testid="gtm-resolve-refusal">
              {refusal}
            </p>
          )}
        </div>
      </Modal>
    </section>
  );
}

/** A marker's kind in words, for the warning's list. */
const MARKER_LABEL: Record<GtmUnfinishedMarkerKind, string> = {
  [GtmUnfinishedMarkerKind.UNSPECIFIED]: "Text to delete",
  [GtmUnfinishedMarkerKind.REVIEW_NOTES]: "Review notes",
  [GtmUnfinishedMarkerKind.SOURCES]: "Sources section",
  [GtmUnfinishedMarkerKind.FOUNDER_PLACEHOLDER]: "Placeholder",
};

const FIELD_LABEL: Record<string, string> = { title: "title", email_subject: "subject", body_md: "body" };

/** Where a marker is, in words: "body, line 12". */
const markerWhere = (m: GtmUnfinishedMarker) => `${FIELD_LABEL[m.field] ?? m.field}, line ${m.line}`;

/**
 * The blocking warning on an item a drafting template left text in for a
 * person to delete or fill: each marker, what it is and where, before anyone
 * presses approve or send. The service refuses those presses while any is
 * left; editing them out (Edit, then Save) clears it.
 */
function UnfinishedWarning({ item }: { item: GtmItem }) {
  return (
    <section
      aria-labelledby="gtm-item-unfinished"
      className="rounded-lg border border-warning/40 bg-warning-surface px-3 py-2 text-warning-ink"
      role="alert"
      data-testid="gtm-item-unfinished"
    >
      <h3 id="gtm-item-unfinished" className="flex items-center gap-2 font-medium">
        <AlertTriangle className="size-4 shrink-0" aria-hidden="true" />
        Not ready to go out
      </h3>
      <p className="mt-1">Delete the notes and sections below and fill each placeholder, then save. Until then it cannot be approved, sent, shared or published.</p>
      <ul className="mt-2 space-y-1">
        {item.unfinishedMarkers.map((m, i) => (
          <li key={`${m.field}-${m.line}-${i}`}>
            <span className="font-medium">{MARKER_LABEL[m.kind]}</span> <span className="break-words font-mono text-code">{m.text}</span> ({markerWhere(m)})
          </li>
        ))}
      </ul>
    </section>
  );
}

/** `value`, once it has stopped changing for `ms`: the claim check runs on a pause in typing, not on every key. */
function useDebounced<T>(value: T, ms: number): T {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setSettled(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return settled;
}

/**
 * The item's link tagging, once the org tags links (GTM › Settings › Links):
 * how many links to the org's sites carry utm_* parameters, or why none do,
 * and the item's own switch. Turning it off strips no tag (edit them out);
 * turning it on tags the links on the next save of a draft or an item in
 * review, never an approved one.
 */
export function ItemLinks({ item }: { item: GtmItem }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const settings = useGetGtmSettings({ orgId }, { enabled: !!orgId, staleTime: 60_000 });
  const update = useUpdateItem({ onSuccess: (res) => onSaved(res.item), onError });
  if (!settings.data?.settings?.links?.taggingEnabled) return null;
  const auto = item.utmTagging !== GtmUtmTagging.OFF;
  const summary =
    item.taggedLinks > 0 ? `${item.taggedLinks} ${item.taggedLinks === 1 ? "link" : "links"} to your sites tagged with utm_* parameters.` : item.linkNote ? `${item.linkNote.charAt(0).toUpperCase()}${item.linkNote.slice(1)}.` : "No link to your sites to tag.";
  return (
    <section aria-label="Links" className="space-y-2" data-testid="gtm-item-links">
      <p className="text-ink-muted" data-testid="gtm-item-links-summary">
        {summary}
      </p>
      {canEdit(item) && item.status !== GtmItemStatus.SENT && (
        <ToggleSwitch
          size="sm"
          checked={auto}
          disabled={update.isPending}
          onChange={(next) => update.mutate({ orgId, id: item.id, expectedRevision: item.revision, utmTagging: next ? GtmUtmTagging.AUTO : GtmUtmTagging.OFF })}
          label="Tag links"
          description={auto ? "Links are tagged when a draft or an item in review is saved." : "Off: links are saved as written. Tags already in the text stay until you edit them out."}
        />
      )}
    </section>
  );
}

/** What a person may do with the item now (lifecycle.ts), each on the revision on screen. */
function ItemActions({ item, mayApprove }: { item: GtmItem; mayApprove: boolean }) {
  const orgId = useGtmOrgId();
  const [approving, setApproving] = useState(false);
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const update = useUpdateItem({
    onSuccess: (res) => {
      onSaved(res.item);
      setApproving(false);
    },
    onError: (e) => (setApproving(false), onError(e)),
  });
  const moveTo = (status: GtmItemStatus) => update.mutate({ orgId, id: item.id, expectedRevision: item.revision, status });
  const pending = update.isPending ? update.variables?.status : undefined;

  if (item.status === GtmItemStatus.SENT) {
    return (
      <p className="border-t border-border pt-4 text-ink-muted">
        {item.sentVia === GtmSendMethod.MAIL_APP
          ? "Sent from your mail app. A sent email is read-only, and replies to it are not tracked."
          : "Sent. A sent email is read-only."}
      </p>
    );
  }
  if (isHeld(item)) return null;
  const approved = item.status === GtmItemStatus.APPROVED || item.status === GtmItemStatus.SCHEDULED;
  return (
    <section aria-label="Actions" className="flex flex-wrap items-center gap-3 border-t border-border pt-4">
      {canApprove(item) && mayApprove && (
        <>
          <PersonActionButton action="approve" subject={item.title} onClick={() => setApproving(true)} disabled={isUnfinished(item)} />
          <PersonActionDialog
            open={approving}
            onClose={() => setApproving(false)}
            action="approve"
            subject={item.title}
            busy={pending === GtmItemStatus.APPROVED}
            onConfirm={() => moveTo(GtmItemStatus.APPROVED)}
          />
        </>
      )}
      <SendBack item={item} />
      {canSchedule(item) && (
        <Button
          variant="outline"
          size="sm"
          leftIcon={<CalendarCheck />}
          onClick={() => moveTo(GtmItemStatus.SCHEDULED)}
          loading={pending === GtmItemStatus.SCHEDULED}
          disabled={isUnfinished(item)}
        >
          Mark scheduled
        </Button>
      )}
      {canResume(item) && (
        <Button variant="outline" size="sm" leftIcon={<Play />} onClick={() => moveTo(GtmItemStatus.DRAFT)} loading={pending === GtmItemStatus.DRAFT}>
          Resume as draft
        </Button>
      )}
      {canPause(item) && (
        <Button variant="ghost" size="sm" leftIcon={<Pause />} onClick={() => moveTo(GtmItemStatus.PAUSED)} loading={pending === GtmItemStatus.PAUSED}>
          Pause
        </Button>
      )}
      {approved && !isEmailItem(item) && <p className="text-ink-muted">Approved. Posting is a separate step; nothing here publishes.</p>}
      {item.status === GtmItemStatus.PUBLISHED && <p className="text-ink-muted">{publishedNote(item)}</p>}
    </section>
  );
}

/** The claim check: which statements in `text` the org's verified facts support, and which block. */
export function ClaimCheck({ orgId, text }: { orgId: string; text: string }) {
  const check = useCheckClaims({ orgId, text }, { enabled: !!orgId && text.trim() !== "", staleTime: 0 });
  const findings: GtmClaimFinding[] = check.data?.findings ?? [];
  const blocking = findings.filter((f) => f.blocking).length;
  return (
    <section aria-labelledby="gtm-item-claims" data-testid="gtm-claim-check">
      <h3 id="gtm-item-claims" className="mb-2 text-sm font-medium text-ink">
        Claim check {blocking > 0 ? <span className="text-danger-ink">· {blocking} blocking</span> : null}
      </h3>
      {text.trim() === "" ? (
        <p className="text-ink-muted">Nothing to check yet.</p>
      ) : check.isPending ? (
        <SkeletonLoader variant="text" count={2} />
      ) : check.isError ? (
        <p className="text-ink-muted">The claim check could not run. Reopen this to try again.</p>
      ) : findings.length === 0 ? (
        <p className="text-ink-muted">No claims found in this copy.</p>
      ) : (
        <ul className="space-y-1.5">
          {findings.map((f, i) => (
            <li key={`${f.mention}-${i}`} className="flex items-start gap-2">
              {f.blocking ? (
                <AlertTriangle className="mt-0.5 size-4 shrink-0 text-danger-ink" aria-label="Blocking" />
              ) : (
                <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-success-ink" aria-label="Supported" />
              )}
              <span className={f.blocking ? "text-ink" : "text-ink-muted"}>
                <span className="font-medium">{f.mention}</span>
                {findingNote(f) ? <span>: {findingNote(f)}</span> : null}
              </span>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function findingNote(f: GtmClaimFinding): string {
  if (f.reason) return f.reason;
  if (f.kind === GtmClaimFindingKind.MATCHED_SOURCED) return `supported by “${f.claimText}”, a sourced fact a person has not verified yet`;
  if (f.kind === GtmClaimFindingKind.MATCHED_VERIFIED && f.claimVerifiedByKind === GtmActorKind.AGENT) {
    return `supported by “${f.claimText}”, verified by an agent on a quote the server found at its source`;
  }
  if (f.claimText) return `supported by “${f.claimText}”`;
  return "";
}
