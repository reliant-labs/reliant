// Copyright (c) 2026 Reliant Labs

/**
 * What came of a sent email (GetItemThread), in the item's dialog: its
 * thread as a conversation, oldest first, our messages apart from the
 * replies from outside; whether it needs a response; "No response needed"
 * (DismissItemResponse); and "Check for replies" (GetItemThread with
 * refresh), which reads Gmail only for the person who sent it. Anyone else
 * sees the stored copy, the button disabled, and why.
 *
 * Every message's text is what a correspondent or the mailbox wrote:
 * untrusted. It is rendered as React text, never as markup (no
 * dangerouslySetInnerHTML, no markdown), so an HTML or script payload in a
 * reply shows as the characters it is.
 *
 * Auto-replies (out of office, vacation) never make a thread need a
 * response; each shows collapsed, labelled, and opens on request.
 */

import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Bot, ChevronDown, ChevronRight, CornerDownLeft, MailCheck, RefreshCw, Send } from "lucide-react";
import { useId, useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { GtmEmailDirection, type GetItemThreadResponse, type GtmEmailMessage } from "@/gen/reliant/v1/gtm_outcomes_pb";
import type { GtmItem } from "@/gen/reliant/v1/gtm_pb";
import { gtmServiceKeys, gtmServiceQueries, useDismissItemResponse, useGetItemThread } from "@/hooks/gtm-service-hooks_gen";

import { usePersonNames } from "../Approvals/usePersonNames";
import { useGtmOrgId } from "./GtmShell";
import { formatWhen, tsMs } from "./ui";
import { useGtmWriteError } from "./writes";

/** The hint beside a disabled "Check for replies": only the sender's refresh reads Gmail. */
export const SENDER_ONLY_HINT = "Only the person who sent this email can check Gmail for replies. You see the copy stored so far.";

/** The thread's messages, oldest first (the server's order; sent_at breaks nothing it already ordered). */
export function threadOrder(messages: readonly GtmEmailMessage[]): GtmEmailMessage[] {
  return messages
    .map((m, i) => ({ m, i }))
    .sort((a, b) => tsMs(a.m.sentAt) - tsMs(b.m.sentAt) || a.i - b.i)
    .map(({ m }) => m);
}

/** The Outcome section of a SENT email's dialog. */
export function ItemOutcome({ item }: { item: GtmItem }) {
  const orgId = useGtmOrgId();
  const queryClient = useQueryClient();
  const personName = usePersonNames(orgId);
  const onWriteError = useGtmWriteError();
  const hintId = useId();
  const thread = useGetItemThread({ orgId, itemId: item.id }, { enabled: !!orgId });
  // What the last "Check for replies" said (its refresh_note), kept here: a later reread of the stored copy has none.
  const [note, setNote] = useState<string | null>(null);

  const refresh = useMutation({
    // Always a fresh read (staleTime 0), never kept (gcTime 0). GtmShell renders nothing before it has the org, so
    // `orgId` is set here; `enabled` says so for the org-scoped read guard.
    mutationFn: () => queryClient.fetchQuery(gtmServiceQueries.getItemThread({ orgId, itemId: item.id, refresh: true }, { enabled: !!orgId, staleTime: 0, gcTime: 0 })),
    onSuccess: (res: GetItemThreadResponse) => {
      // The refreshed thread is the stored copy now; the item's reply state may have moved with it.
      queryClient.setQueryData(gtmServiceKeys.getItemThread({ orgId, itemId: item.id }), res);
      setNote(res.refreshNote || (res.refreshed ? "Checked Gmail just now." : null));
      void queryClient.invalidateQueries({ queryKey: gtmServiceKeys.getItem.all });
      void queryClient.invalidateQueries({ queryKey: gtmServiceKeys.listItems.all });
    },
    onError: () => setNote(null),
    meta: { silenceErrorToast: true },
  });
  const dismiss = useDismissItemResponse({ onError: onWriteError });

  const state = thread.data?.state;
  const needsResponse = state ? state.needsResponse : item.needsResponse;
  const dismissedAt = state ? state.responseDismissedAt : item.responseDismissedAt;
  const dismissedBy = state ? state.responseDismissedBy : item.responseDismissedBy;
  const canRefresh = thread.data?.canRefresh ?? false;
  const messages = threadOrder(thread.data?.messages ?? []);

  return (
    <section aria-labelledby="gtm-item-outcome" className="space-y-3 border-t border-border pt-5" data-testid="gtm-item-outcome">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 id="gtm-item-outcome" className="text-sm font-medium text-ink">
            Outcome
          </h3>
          {needsResponse && <Badge label="Needs response" variant="warning" size="sm" dot />}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {needsResponse && (
            <Button
              variant="outline"
              size="xs"
              leftIcon={<MailCheck />}
              onClick={() => dismiss.mutate({ orgId, itemId: item.id })}
              loading={dismiss.isPending}
            >
              No response needed
            </Button>
          )}
          {/* Only once the server has said who may refresh: before that, or when the read failed, there is nothing to decide it on. */}
          {thread.data && (
            <Button
              variant="outline"
              size="xs"
              leftIcon={<RefreshCw />}
              onClick={() => refresh.mutate()}
              loading={refresh.isPending}
              disabled={!canRefresh}
              aria-describedby={!canRefresh ? hintId : undefined}
            >
              Check for replies
            </Button>
          )}
        </div>
      </div>

      {thread.data && !canRefresh && (
        <p id={hintId} className="text-xs text-ink-muted" data-testid="gtm-outcome-sender-only">
          {SENDER_ONLY_HINT}
        </p>
      )}
      {note && (
        <p className="rounded-lg border border-border bg-surface-muted px-3 py-2 text-ink-muted" role="status" data-testid="gtm-outcome-refresh-note">
          {note}
        </p>
      )}
      {refresh.isError && (
        <p className="rounded-lg border border-border bg-surface-muted px-3 py-2 text-ink" role="alert" data-testid="gtm-outcome-refresh-error">
          Couldn&apos;t check for replies. Try again in a moment.
        </p>
      )}
      {!needsResponse && dismissedAt && (
        <p className="text-xs text-ink-muted" data-testid="gtm-outcome-dismissed">
          Marked no response needed{dismissedBy ? ` by ${personName(dismissedBy)}` : ""}, {formatWhen(dismissedAt)}.
        </p>
      )}

      {thread.isPending ? (
        <SkeletonLoader variant="text" count={3} />
      ) : thread.isError ? (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-surface-muted px-3 py-2" role="alert" data-testid="gtm-outcome-error">
          <span className="text-ink-muted">Couldn&apos;t load this email&apos;s thread.</span>
          <Button variant="ghost" size="xs" onClick={() => void thread.refetch()} loading={thread.isFetching}>
            Try again
          </Button>
        </div>
      ) : messages.length === 0 ? (
        <p className="rounded-lg border border-dashed border-border px-3 py-4 text-center text-ink-muted" data-testid="gtm-outcome-empty">
          Nothing stored for this thread yet. Replies show up here once they are recorded.
        </p>
      ) : (
        <ol className="space-y-2" aria-label="Email thread, oldest first" data-testid="gtm-outcome-thread">
          {messages.map((m) => (
            <li key={m.id}>{m.autoReply ? <AutoReply message={m} /> : <ThreadMessage message={m} />}</li>
          ))}
        </ol>
      )}
    </section>
  );
}

const outbound = (m: GtmEmailMessage) => m.direction === GtmEmailDirection.OUTBOUND;

/** Who and when, for a message's header. */
function MessageMeta({ message }: { message: GtmEmailMessage }) {
  return (
    <span className="flex min-w-0 basis-full flex-wrap items-baseline gap-x-1 text-xs text-ink-muted sm:basis-0 sm:flex-1">
      {/* <bdi>: a sender's name in another script, or with bidi controls in it, cannot reorder what follows. */}
      <bdi className="max-w-full truncate font-medium text-ink" data-testid="gtm-outcome-from">
        {message.fromAddr || (outbound(message) ? "You" : "Unknown sender")}
      </bdi>
      {message.sentAt ? <span className="whitespace-nowrap">· {formatWhen(message.sentAt)}</span> : null}
    </span>
  );
}

/** A message's text, as text: never parsed as HTML or markdown. */
function MessageBody({ message }: { message: GtmEmailMessage }) {
  const text = message.bodyText || message.snippet;
  return (
    <>
      {message.bodyPurged ? (
        <p className="text-xs italic text-ink-muted">
          The body was removed by the org&apos;s retention setting.
          {message.snippet ? (
            <>
              {" "}
              Preview: <bdi>{message.snippet}</bdi>
            </>
          ) : null}
        </p>
      ) : (
        <div dir="auto" className="whitespace-pre-wrap break-words text-sm text-ink" data-testid="gtm-outcome-body">
          {text || "No text."}
        </div>
      )}
      {message.bodyTruncated && (
        <p className="mt-2 text-xs text-ink-muted" data-testid="gtm-outcome-truncated">
          Truncated: only the start of this message is stored. Read the rest in Gmail.
        </p>
      )}
    </>
  );
}

/** One message of the thread: ours (from the mailbox) or a reply from outside, each styled and labelled apart. */
function ThreadMessage({ message }: { message: GtmEmailMessage }) {
  const ours = outbound(message);
  return (
    <article
      aria-label={`${ours ? "Sent" : "Reply"} from ${message.fromAddr || (ours ? "you" : "an unknown sender")}`}
      className={
        ours
          ? "rounded-lg border border-border bg-surface-muted p-3"
          : "rounded-lg border border-border-strong border-l-4 bg-surface p-3"
      }
      data-direction={ours ? "outbound" : "inbound"}
      data-testid="gtm-outcome-message"
    >
      <header className="mb-1.5 flex flex-wrap items-center gap-2">
        {ours ? <Tag icon={<Send className="size-3" aria-hidden="true" />}>Sent</Tag> : <Tag icon={<CornerDownLeft className="size-3" aria-hidden="true" />}>From outside</Tag>}
        {message.bodyTruncated && <Tag>Truncated</Tag>}
        <MessageMeta message={message} />
      </header>
      {message.subject && (
        <p className="mb-1 truncate text-xs text-ink-muted">
          Subject: <bdi data-testid="gtm-outcome-subject">{message.subject}</bdi>
        </p>
      )}
      <MessageBody message={message} />
    </article>
  );
}

/** An auto-reply: collapsed to one labelled line; its text opens on request. */
function AutoReply({ message }: { message: GtmEmailMessage }) {
  const [open, setOpen] = useState(false);
  const bodyId = useId();
  return (
    <article
      aria-label={`Auto-reply from ${message.fromAddr || "an unknown sender"}`}
      className="rounded-lg border border-dashed border-border bg-surface p-2"
      data-direction={outbound(message) ? "outbound" : "inbound"}
      data-testid="gtm-outcome-auto-reply"
    >
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-expanded={open}
        aria-controls={bodyId}
        className="flex w-full flex-wrap items-center gap-2 rounded-sm text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {open ? <ChevronDown className="size-3.5 shrink-0 text-ink-muted" aria-hidden="true" /> : <ChevronRight className="size-3.5 shrink-0 text-ink-muted" aria-hidden="true" />}
        <Tag icon={<Bot className="size-3" aria-hidden="true" />}>Auto-reply</Tag>
        {message.bodyTruncated && <Tag>Truncated</Tag>}
        <MessageMeta message={message} />
        <span className="sr-only">{open ? "Hide" : "Show"} the auto-reply</span>
      </button>
      <div id={bodyId} hidden={!open} className="mt-2 border-t border-border pt-2">
        {open && <MessageBody message={message} />}
      </div>
    </article>
  );
}
