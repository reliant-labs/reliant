// Copyright (c) 2026 Reliant Labs

/**
 * Signals › Inbox: signals by score, best first (ListSignals), filtered by
 * status and source. Each says where the thread is, how old, its score, why
 * it fits and a draft. A person decides each one (UpdateSignal on the
 * revision read): Mark replied records the URL of the reply they posted by
 * hand, Dismiss takes an optional reason, Reopen makes a decided one NEW
 * again, and Plan a post makes a DRAFT item from it and links it.
 *
 * Every text on a signal (title, excerpt, author, where, why, draft) came
 * from a third party or an agent reading one: it renders as plain text,
 * never as markdown or HTML.
 */

import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  ExternalLink,
  FilePlus2,
  Link2,
  RotateCcw,
  X,
} from "lucide-react";
import { WorkflowsIcon } from "@/components/icons/WorkflowsIcon";
import { useState } from "react";

import Button from "@/components/forge-ui/button";
import EmptyState from "@/components/forge-ui/empty_state";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import Textarea from "@/components/forge-ui/textarea";
import { GtmItemFormat, GtmItemStatus } from "@/gen/reliant/v1/gtm_pb";
import {
  GtmSignalStatus,
  type GtmSignal,
  type GtmSignalSource,
} from "@/gen/reliant/v1/gtm_signals_pb";
import {
  useCreateItem,
  useCreateSignal,
  useListSignals,
  useUpdateSignal,
} from "@/hooks/gtm-service-hooks_gen";
import { toast } from "@/lib/toast-manager";

import { AskAgentButton } from "../shared/AskAgentButton";
import { SIGNAL_WATCH_PROMPT } from "../shared/askAgent";
import { useGtmOrgId } from "../shared/GtmShell";
import { ItemDialog } from "../shared/ItemDialog";
import { WORKFLOW_CHAT_OPENED } from "../shared/SuggestedWorkflow";
import { OutboundLink, tsMs } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";
import {
  ageLabel,
  draftLabel,
  INBOX_SOURCES,
  INBOX_STATUSES,
  isHttpsUrl,
  scoreLabel,
  SOURCE_LABEL,
} from "./signals";

const SELECT =
  "h-9 rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** The most signals one page reads. */
const PAGE_SIZE = 100;

export function InboxTab({ onSetUpMonitor }: { onSetUpMonitor: () => void }) {
  const orgId = useGtmOrgId();
  const [status, setStatus] = useState<GtmSignalStatus>(GtmSignalStatus.NEW);
  const [source, setSource] = useState<GtmSignalSource | 0>(0);
  const [pageTokens, setPageTokens] = useState<string[]>([]);
  const signalsQ = useListSignals(
    {
      orgId,
      statuses: [status],
      sources: source ? [source] : [],
      pageSize: PAGE_SIZE,
      pageToken: pageTokens.at(-1) ?? "",
    },
    { enabled: !!orgId },
  );
  // The item a planned post made, opened once it exists.
  const [openItemId, setOpenItemId] = useState<string | null>(null);
  const [replying, setReplying] = useState<GtmSignal | null>(null);
  const [dismissing, setDismissing] = useState<GtmSignal | null>(null);
  const signals = signalsQ.data?.signals ?? [];
  const filtered = status !== GtmSignalStatus.NEW || source !== 0;

  return (
    <div className="space-y-4" data-testid="gtm-signals-inbox">
      <PasteThread />
      <div className="flex flex-wrap items-center gap-3">
        <label className="flex items-center gap-2 text-sm text-ink-muted">
          Status
          <select
            className={SELECT}
            value={status}
            onChange={(e) => {
              setStatus(Number(e.target.value) as GtmSignalStatus);
              setPageTokens([]);
            }}
          >
            {INBOX_STATUSES.map((s) => (
              <option key={s.id} value={s.id}>
                {s.label}
              </option>
            ))}
          </select>
        </label>
        <label className="flex items-center gap-2 text-sm text-ink-muted">
          Source
          <select
            className={SELECT}
            value={source}
            onChange={(e) => {
              setSource(Number(e.target.value) as GtmSignalSource | 0);
              setPageTokens([]);
            }}
          >
            <option value={0}>All sources</option>
            {INBOX_SOURCES.map((s) => (
              <option key={s} value={s}>
                {SOURCE_LABEL[s]}
              </option>
            ))}
          </select>
        </label>
        {signalsQ.data && (
          <span className="text-sm tabular-nums text-ink-muted">
            {signalsQ.data.newCount.toString()} new
          </span>
        )}
      </div>

      {signalsQ.isPending ? (
        <SkeletonLoader variant="card" count={2} />
      ) : signalsQ.isError ? (
        <EmptyState
          title="Couldn't load signals"
          description="Something went wrong reading this org's signals."
          actionLabel="Try again"
          onAction={() => void signalsQ.refetch()}
        />
      ) : signals.length === 0 ? (
        filtered ? (
          <p className="rounded-lg border border-border bg-surface px-4 py-6 text-center text-sm text-ink-muted">
            No signals match these filters.
          </p>
        ) : (
          <InboxEmpty onSetUpMonitor={onSetUpMonitor} />
        )
      ) : (
        <ul className="space-y-3" aria-label="Signals">
          {signals.map((s) => (
            <SignalRow
              key={s.id}
              signal={s}
              onReply={() => setReplying(s)}
              onDismiss={() => setDismissing(s)}
              onOpenItem={setOpenItemId}
            />
          ))}
        </ul>
      )}

      <div className="flex gap-2">
        {pageTokens.length > 0 && (
          <Button
            variant="secondary"
            size="sm"
            onClick={() => setPageTokens((tokens) => tokens.slice(0, -1))}
          >
            Previous page
          </Button>
        )}
        {signalsQ.data?.nextPageToken && (
          <Button
            variant="secondary"
            size="sm"
            disabled={signalsQ.isFetching}
            onClick={() => setPageTokens((tokens) => [...tokens, signalsQ.data!.nextPageToken])}
          >
            Next page
          </Button>
        )}
      </div>

      {replying && (
        <ReplyDialog
          key={`${replying.id}@${replying.revision}`}
          signal={replying}
          onClose={() => setReplying(null)}
        />
      )}
      {dismissing && (
        <DismissDialog
          key={`${dismissing.id}@${dismissing.revision}`}
          signal={dismissing}
          onClose={() => setDismissing(null)}
        />
      )}
      <ItemDialog itemId={openItemId} onClose={() => setOpenItemId(null)} />
    </div>
  );
}

/** No signals at all: what makes them come in. */
function InboxEmpty({ onSetUpMonitor }: { onSetUpMonitor: () => void }) {
  return (
    <div
      className="space-y-3 rounded-lg border border-border bg-surface p-5"
      data-testid="gtm-signals-empty"
    >
      <h2 className="text-base font-semibold text-ink">No signals yet</h2>
      <ol className="list-decimal space-y-1 pl-5 text-sm text-ink-muted">
        <li>
          Set up a monitor: what to search Hacker News for, and turn it on.
        </li>
        <li>
          Enable the Signal watch workflow: every 2 hours, with no machine, it
          searches with your monitors and leaves a digest in your Inbox.
        </li>
      </ol>
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="secondary" size="sm" onClick={onSetUpMonitor}>
          Set up a monitor
        </Button>
        <AskAgentButton
          slug="signal-watch"
          label="Set up Signal watch"
          icon={<WorkflowsIcon />}
          variant="outline"
          prompt={SIGNAL_WATCH_PROMPT}
          startedToast={WORKFLOW_CHAT_OPENED}
          preferWorkspace={false}
        />
      </div>
    </div>
  );
}

/** One signal: where and what, why it fits, the draft, and the person's decisions. */
function SignalRow({
  signal,
  onReply,
  onDismiss,
  onOpenItem,
}: {
  signal: GtmSignal;
  onReply: () => void;
  onDismiss: () => void;
  onOpenItem: (id: string) => void;
}) {
  const orgId = useGtmOrgId();
  const [showDraft, setShowDraft] = useState(false);
  const onError = useGtmWriteError();
  const update = useUpdateSignal({ onError });
  const createItem = useCreateItem();
  const [planning, setPlanning] = useState(false);
  const decided = signal.status !== GtmSignalStatus.NEW;
  const age = ageLabel(tsMs(signal.postedAt) || tsMs(signal.createdAt));

  const copyDraft = () =>
    void navigator.clipboard?.writeText(signal.draftMd).then(
      () => toast.success("Draft copied"),
      () =>
        toast.warning(
          "Couldn't copy the draft: select it and copy it by hand.",
        ),
    );

  async function planPost() {
    setPlanning(true);
    try {
      const res = await createItem.mutateAsync({
        orgId,
        reviewerEnforced: true,
        format: GtmItemFormat.SHORT_POST,
        title: (signal.title.trim() || signal.url).slice(0, 300),
        bodyMd: `From a signal: ${signal.url}`,
        status: GtmItemStatus.DRAFT,
      });
      const itemId = res.item?.id ?? "";
      if (itemId) {
        await update.mutateAsync({
          orgId,
          id: signal.id,
          expectedRevision: signal.revision,
          itemId,
        });
        onOpenItem(itemId);
      }
    } catch (error) {
      onError(error);
    } finally {
      setPlanning(false);
    }
  }

  return (
    <li
      className="space-y-2 rounded-lg border border-border bg-surface p-4"
      data-testid="gtm-signal"
    >
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 flex-1 space-y-1">
          <p
            className="break-words font-medium text-ink"
            data-testid="gtm-signal-title"
          >
            {signal.title || signal.url}
          </p>
          <p className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-ink-muted">
            <Tag>{SOURCE_LABEL[signal.source] ?? "Unknown"}</Tag>
            {signal.whereLabel && <span>{signal.whereLabel}</span>}
            {signal.author && <span>by {signal.author}</span>}
            {age && <span>{age}</span>}
          </p>
        </div>
        <span
          className="shrink-0 text-right"
          aria-label={`Score ${scoreLabel(signal.score)}`}
        >
          <span className="block text-lg font-semibold tabular-nums text-ink">
            {scoreLabel(signal.score)}
          </span>
          <span className="block text-xs text-ink-muted">score</span>
        </span>
      </div>
      {signal.excerpt && (
        <p className="whitespace-pre-wrap break-words text-sm text-ink-muted">
          {signal.excerpt}
        </p>
      )}
      {signal.why && (
        <p className="whitespace-pre-wrap break-words text-sm text-ink">
          <span className="font-medium">Why: </span>
          {signal.why}
        </p>
      )}
      {decided && <DecisionLine signal={signal} />}
      {signal.draftMd && (
        <div className="space-y-2">
          <button
            type="button"
            onClick={() => setShowDraft((v) => !v)}
            aria-expanded={showDraft}
            className="inline-flex items-center gap-1 rounded-sm text-sm font-medium text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {showDraft ? (
              <ChevronDown className="size-4" aria-hidden="true" />
            ) : (
              <ChevronRight className="size-4" aria-hidden="true" />
            )}
            {draftLabel(signal)}
          </button>
          {showDraft && (
            <div
              className="whitespace-pre-wrap break-words rounded-lg border border-border bg-surface-sunken p-3 text-sm text-ink"
              data-testid="gtm-signal-draft"
            >
              {signal.draftMd}
            </div>
          )}
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2 pt-1">
        <OutboundLink
          url={signal.url}
          className="inline-flex items-center gap-1 rounded-sm text-sm font-medium text-ink underline underline-offset-2 hover:text-ink-muted"
        >
          Open thread
          <ExternalLink className="size-3.5" aria-hidden="true" />
        </OutboundLink>
        {signal.draftMd && (
          <Button
            variant="ghost"
            size="xs"
            leftIcon={<Copy />}
            onClick={copyDraft}
          >
            Copy draft
          </Button>
        )}
        {decided ? (
          <Button
            variant="ghost"
            size="xs"
            leftIcon={<RotateCcw />}
            loading={update.isPending}
            onClick={() =>
              update.mutate({
                orgId,
                id: signal.id,
                expectedRevision: signal.revision,
                status: GtmSignalStatus.NEW,
              })
            }
          >
            Reopen
          </Button>
        ) : (
          <>
            <Button
              variant="ghost"
              size="xs"
              leftIcon={<Check />}
              onClick={onReply}
              aria-haspopup="dialog"
            >
              Mark replied
            </Button>
            <Button
              variant="ghost"
              size="xs"
              leftIcon={<X />}
              onClick={onDismiss}
              aria-haspopup="dialog"
            >
              Dismiss
            </Button>
          </>
        )}
        {signal.itemId ? (
          <Button
            variant="ghost"
            size="xs"
            leftIcon={<Link2 />}
            onClick={() => onOpenItem(signal.itemId)}
          >
            Open planned post
          </Button>
        ) : (
          <Button
            variant="ghost"
            size="xs"
            leftIcon={<FilePlus2 />}
            loading={planning}
            onClick={() => void planPost()}
          >
            Plan a post
          </Button>
        )}
      </div>
    </li>
  );
}

/** How a decided signal was decided. */
function DecisionLine({ signal }: { signal: GtmSignal }) {
  if (signal.status === GtmSignalStatus.REPLIED) {
    return (
      <p className="text-sm text-ink-muted">
        Replied:{" "}
        <OutboundLink
          url={signal.repliedUrl}
          className="break-all text-ink underline underline-offset-2"
        >
          {signal.repliedUrl}
        </OutboundLink>
      </p>
    );
  }
  if (signal.status === GtmSignalStatus.DISMISSED) {
    return (
      <p className="whitespace-pre-wrap break-words text-sm text-ink-muted">
        Dismissed{signal.dismissReason ? `: ${signal.dismissReason}` : "."}
      </p>
    );
  }
  return null;
}

/** Mark replied: the URL of the reply the person posted by hand (https, required). */
function ReplyDialog({
  signal,
  onClose,
}: {
  signal: GtmSignal;
  onClose: () => void;
}) {
  const orgId = useGtmOrgId();
  const [url, setUrl] = useState("");
  const onWriteError = useGtmWriteError();
  const update = useUpdateSignal({
    onSuccess: onClose,
    onError: (error) => {
      onWriteError(error);
      onClose();
    },
  });
  const valid = isHttpsUrl(url);
  return (
    <Modal
      open
      onClose={onClose}
      title="Mark replied"
      description="Paste the link to the reply you posted. Reliant never posts it for you."
      footer={
        <div className="flex gap-2">
          <Button
            variant="secondary"
            size="sm"
            onClick={onClose}
            disabled={update.isPending}
          >
            Cancel
          </Button>
          <Button
            variant="primary"
            size="sm"
            loading={update.isPending}
            disabled={!valid}
            onClick={() =>
              update.mutate({
                orgId,
                id: signal.id,
                expectedRevision: signal.revision,
                status: GtmSignalStatus.REPLIED,
                repliedUrl: url.trim(),
              })
            }
          >
            Mark replied
          </Button>
        </div>
      }
    >
      <div className="space-y-1.5">
        <label className="block space-y-1.5 text-sm">
          <span className="font-medium text-ink">URL of your reply</span>
          <Input
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder="https://news.ycombinator.com/item?id=…"
          />
        </label>
        {url.trim() && !valid && (
          <span className="block text-xs text-ink-muted">
            Needs a link starting with https://
          </span>
        )}
      </div>
    </Modal>
  );
}

/** Dismiss, with an optional reason. */
function DismissDialog({
  signal,
  onClose,
}: {
  signal: GtmSignal;
  onClose: () => void;
}) {
  const orgId = useGtmOrgId();
  const [reason, setReason] = useState("");
  const onWriteError = useGtmWriteError();
  const update = useUpdateSignal({
    onSuccess: onClose,
    onError: (error) => {
      onWriteError(error);
      onClose();
    },
  });
  return (
    <Modal
      open
      onClose={onClose}
      title="Dismiss signal"
      footer={
        <div className="flex gap-2">
          <Button
            variant="secondary"
            size="sm"
            onClick={onClose}
            disabled={update.isPending}
          >
            Cancel
          </Button>
          <Button
            variant="primary"
            size="sm"
            loading={update.isPending}
            onClick={() =>
              update.mutate({
                orgId,
                id: signal.id,
                expectedRevision: signal.revision,
                status: GtmSignalStatus.DISMISSED,
                dismissReason: reason.trim().slice(0, 500),
              })
            }
          >
            Dismiss
          </Button>
        </div>
      }
    >
      <label className="block space-y-1.5 text-sm">
        <span className="font-medium text-ink">Reason (optional)</span>
        <Textarea
          value={reason}
          onChange={(e) => setReason(e.target.value)}
          rows={3}
          maxLength={500}
        />
      </label>
    </Modal>
  );
}

/** Paste a thread: a person adds a thread the watcher does not read (Reddit, a forum) as a NEW signal. */
function PasteThread() {
  const orgId = useGtmOrgId();
  const [open, setOpen] = useState(false);
  const [url, setUrl] = useState("");
  const [title, setTitle] = useState("");
  const [where, setWhere] = useState("");
  const onError = useGtmWriteError();
  const createS = useCreateSignal({
    onSuccess: (res) => {
      toast.success(
        res.created
          ? "Thread added to the inbox"
          : "That thread is already in the inbox",
      );
      setUrl("");
      setTitle("");
      setWhere("");
      setOpen(false);
    },
    onError,
  });
  const valid = isHttpsUrl(url);
  if (!open) {
    return (
      <div className="flex flex-wrap items-center gap-3">
        <Button variant="secondary" size="sm" onClick={() => setOpen(true)}>
          Paste a thread
        </Button>
        <span className="text-xs text-ink-muted">
          Reddit threads come in this way: Reliant does not read Reddit
          automatically.
        </span>
      </div>
    );
  }
  return (
    <form
      className="space-y-3 rounded-lg border border-border bg-surface p-4"
      data-testid="gtm-signal-paste"
      onSubmit={(e) => {
        e.preventDefault();
        if (valid)
          createS.mutate({
            orgId,
            url: url.trim(),
            title: title.trim().slice(0, 300),
            whereLabel: where.trim().slice(0, 200),
          });
      }}
    >
      <p className="text-sm text-ink-muted">
        Reddit threads come in this way: Reliant does not read Reddit
        automatically.
      </p>
      <div className="grid gap-3 sm:grid-cols-3">
        <label className="block space-y-1.5 text-sm sm:col-span-3">
          <span className="font-medium text-ink">Thread URL</span>
          <Input
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder="https://www.reddit.com/r/…"
          />
        </label>
        <label className="block space-y-1.5 text-sm sm:col-span-2">
          <span className="font-medium text-ink">Title (optional)</span>
          <Input value={title} onChange={(e) => setTitle(e.target.value)} />
        </label>
        <label className="block space-y-1.5 text-sm">
          <span className="font-medium text-ink">Where (optional)</span>
          <Input
            value={where}
            onChange={(e) => setWhere(e.target.value)}
            placeholder="r/coffee"
          />
        </label>
      </div>
      <div className="flex gap-2">
        <Button
          variant="secondary"
          size="sm"
          type="button"
          onClick={() => setOpen(false)}
        >
          Cancel
        </Button>
        <Button
          variant="primary"
          size="sm"
          type="submit"
          loading={createS.isPending}
          disabled={!valid}
        >
          Add thread
        </Button>
      </div>
    </form>
  );
}
