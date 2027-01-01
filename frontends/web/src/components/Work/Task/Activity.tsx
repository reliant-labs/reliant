// Copyright (c) 2026 Reliant Labs

/**
 * Comments and history of a task or a goal, oldest at the top, with the box
 * to write a comment. Older changes are folded until asked for.
 */

import { Check, ChevronRight, CircleDot, Hourglass, Link2, Pencil, Plus, UserRound, X } from "lucide-react";
import { useEffect, useId, useState } from "react";

import { SafeMarkdown } from "@/components/Chat/SafeMarkdown";
import Button from "@/components/forge-ui/button";
import { WorkActorKind, type WorkComment, type WorkEvent } from "@/gen/reliant/v1/work_pb";
import { useListWorkCommentsInfinite, useListWorkEventsInfinite } from "@/hooks/work-service-hooks_gen";
import { cn } from "@/lib/utils";

import { AgentAvatar, LaneIcon, LiveSpinner, PersonAvatar } from "../shared/icons";
import { dateOf, historyTime } from "../shared/model";
import type { Who } from "../shared/people";
import { LIVE } from "../shared/queries";
import { FOCUS_RING, WriteError } from "../shared/ui";
import { useWorkWrite } from "../shared/writes";
import { eventSentence, type Sentence } from "./history";

export type ActivityTarget = { taskId: string; goalId?: never } | { goalId: string; taskId?: never };

type Show = "all" | "comments" | "history";
const SHOWS: { id: Show; label: string }[] = [
  { id: "all", label: "All" },
  { id: "comments", label: "Comments" },
  { id: "history", label: "History" },
];

/** How many of the latest changes show before the rest are folded away. */
const RECENT = 4;

type Entry =
  | { kind: "comment"; at: number; comment: WorkComment }
  | { kind: "event"; at: number; event: WorkEvent; sentence: Sentence };

const millis = (date: Date | null) => date?.getTime() ?? 0;

export function Activity({
  orgId,
  target,
  comments: newest,
  commentCount,
  who,
}: {
  orgId: string;
  target: ActivityTarget;
  /** The newest comments, oldest first (the task or goal read's own). */
  comments: WorkComment[];
  commentCount: number;
  who: Who;
}) {
  const headingId = useId();
  const [show, setShow] = useState<Show>("all");
  const [unfolded, setUnfolded] = useState(false);
  const [allComments, setAllComments] = useState(false);

  const events = useListWorkEventsInfinite({ orgId, ...target, pageSize: 50 }, { ...LIVE, enabled: !!orgId });
  const older = useListWorkCommentsInfinite({ orgId, ...target, pageSize: 200 }, { ...LIVE, enabled: !!orgId && allComments });
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = older;
  useEffect(() => {
    if (allComments && hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [allComments, hasNextPage, isFetchingNextPage, fetchNextPage]);

  const comments = allComments && older.data && !older.hasNextPage ? older.data.pages.flatMap((page) => page.comments) : newest;
  const loaded = events.data?.pages.flatMap((page) => page.events) ?? [];
  const unread = (events.data?.pages[0]?.totalCount ?? 0) - loaded.length;

  const history: Entry[] = loaded
    .map((event) => ({ kind: "event" as const, at: millis(dateOf(event.occurredAt)), event, sentence: eventSentence(event, who) }))
    .filter((entry): entry is Extract<Entry, { kind: "event" }> => entry.sentence !== null)
    .reverse();

  // In "All", the first change and the latest few show; the middle is folded.
  const folded = new Set<Entry>();
  if (show === "all" && !unfolded && history.length > RECENT + 1) {
    for (const entry of history.slice(0, -RECENT)) {
      if (entry.kind === "event" && entry.sentence.mark !== "created") folded.add(entry);
    }
  }
  const entries: Entry[] = [
    ...(show !== "comments" ? history.filter((entry) => !folded.has(entry)) : []),
    ...(show !== "history" ? comments.map((comment) => ({ kind: "comment" as const, at: millis(dateOf(comment.createdAt)), comment })) : []),
  ].sort((a, b) => a.at - b.at);

  const hiddenChanges = show === "comments" ? 0 : folded.size + (unfolded || show === "history" ? 0 : Math.max(0, unread));
  const hiddenComments = show !== "history" && comments === newest ? Math.max(0, commentCount - newest.length) : 0;
  const foldAt = entries.findIndex((entry) => !(entry.kind === "event" && entry.sentence.mark === "created"));

  const fold = (
    <li key="fold">
      <button
        type="button"
        onClick={() => {
          setUnfolded(true);
          if (unread > 0) void events.fetchNextPage();
        }}
        className={cn("flex items-center gap-3 text-ui text-primary-ink hover:underline", FOCUS_RING)}
      >
        <ChevronRight className="size-4" aria-hidden="true" />
        {unread > 0 ? "Show earlier changes" : `Show ${hiddenChanges} more change${hiddenChanges === 1 ? "" : "s"}`}
      </button>
    </li>
  );

  return (
    <section aria-labelledby={headingId} className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id={headingId} className="text-section text-foreground">
          Comments and history
        </h2>
        <div role="group" aria-label="Show" className="flex gap-1 rounded-lg border border-border p-0.5">
          {SHOWS.map((option) => (
            <button
              key={option.id}
              type="button"
              aria-pressed={show === option.id}
              onClick={() => setShow(option.id)}
              className={cn("px-2.5 py-1 text-ui", FOCUS_RING, show === option.id ? "bg-foreground/10 text-foreground" : "text-muted-foreground hover:text-foreground")}
            >
              {option.label}
            </button>
          ))}
        </div>
      </div>

      {events.isError && !events.data && show !== "comments" && (
        <p role="alert" className="text-ui text-muted-foreground">
          Couldn&apos;t read the history.{" "}
          <button type="button" onClick={() => void events.refetch()} className={cn("text-primary-ink hover:underline", FOCUS_RING)}>
            Try again
          </button>
        </p>
      )}

      {hiddenComments > 0 && (
        <button type="button" onClick={() => setAllComments(true)} className={cn("text-ui text-primary-ink hover:underline", FOCUS_RING)}>
          Show {hiddenComments} earlier comment{hiddenComments === 1 ? "" : "s"}
        </button>
      )}

      <ol className="space-y-3">
        {entries.map((entry, i) => (
          <FoldedEntry key={entry.kind === "comment" ? entry.comment.id : entry.event.id} fold={hiddenChanges > 0 && i === foldAt ? fold : null}>
            {entry.kind === "comment" ? <CommentEntry comment={entry.comment} who={who} /> : <EventEntry event={entry.event} sentence={entry.sentence} who={who} />}
          </FoldedEntry>
        ))}
        {hiddenChanges > 0 && foldAt < 0 && fold}
      </ol>

      {(show === "history" || (show === "all" && unfolded)) && events.hasNextPage && (
        <Button variant="ghost" size="sm" onClick={() => void events.fetchNextPage()} loading={events.isFetchingNextPage}>
          Show earlier changes
        </Button>
      )}

      <CommentBox orgId={orgId} target={target} />
    </section>
  );
}

function FoldedEntry({ fold, children }: { fold: React.ReactNode; children: React.ReactNode }) {
  return (
    <>
      {fold}
      {children}
    </>
  );
}

function Mark({ sentence }: { sentence: Sentence }) {
  const icon = "size-4 text-muted-foreground";
  switch (sentence.mark) {
    case "created":
      return <Plus className={icon} />;
    case "moved":
      return sentence.category ? <LaneIcon category={sentence.category} /> : <CircleDot className={icon} />;
    case "changed":
      return <Pencil className={icon} />;
    case "assigned":
      return <UserRound className={icon} />;
    case "waiting":
      return <Hourglass className={icon} />;
    case "linked":
      return <Link2 className={icon} />;
    case "working":
      // Still: a past entry must not read as work going on now.
      return <LiveSpinner className="animate-none" />;
    case "done":
      return <Check className={icon} />;
    case "failed":
      return <X className="size-4 text-destructive" />;
  }
}

function EventEntry({ event, sentence, who }: { event: WorkEvent; sentence: Sentence; who: Who }) {
  return (
    <li className="flex items-start gap-3 text-ui">
      <span aria-hidden="true" className="flex size-5 shrink-0 items-center justify-center">
        <Mark sentence={sentence} />
      </span>
      {/* The time sits on the words' baseline, not at the row's top. */}
      <div className="flex min-w-0 flex-1 items-baseline gap-3">
        <p className="min-w-0 flex-1 break-words text-muted-foreground">
          {!sentence.whole && <span className="text-foreground">{who.authorName(event.actor)}</span>} {sentence.text}
          {sentence.object && <span className="text-foreground"> {sentence.object}</span>}
        </p>
        <Time at={dateOf(event.occurredAt)} />
      </div>
    </li>
  );
}

function CommentEntry({ comment, who }: { comment: WorkComment; who: Who }) {
  const name = who.authorName(comment.author);
  return (
    <li className="flex items-start gap-3 py-1">
      {comment.author?.kind === WorkActorKind.PERSON ? <PersonAvatar name={who.personInitialName(comment.author.userId)} /> : <AgentAvatar />}
      <div className="min-w-0 flex-1">
        <p className="flex items-baseline gap-2">
          <span className="text-ui font-medium text-foreground">{name}</span>
          <Time at={dateOf(comment.createdAt)} />
        </p>
        <div className="mt-0.5 break-words text-ui text-foreground">
          <SafeMarkdown text={comment.body} />
        </div>
      </div>
    </li>
  );
}

function Time({ at }: { at: Date | null }) {
  if (!at) return null;
  return (
    <time dateTime={at.toISOString()} title={at.toLocaleString()} className="shrink-0 text-meta tabular-nums text-muted-foreground">
      {historyTime(at)}
    </time>
  );
}

function CommentBox({ orgId, target }: { orgId: string; target: ActivityTarget }) {
  const [body, setBody] = useState("");
  const { run, error, clearError, busy } = useWorkWrite();
  const fieldId = useId();
  const send = async () => {
    if (!body.trim() || busy) return;
    const result = await run((m) => m.addWorkComment({ orgId, ...target, body: body.trim() }));
    if (result.ok) setBody("");
  };
  return (
    <div className="space-y-2">
      <label htmlFor={fieldId} className="sr-only">
        Write a comment
      </label>
      <div className="flex items-end gap-2 rounded-xl border border-border px-3 py-1.5 focus-within:ring-2 focus-within:ring-ring">
        <textarea
          id={fieldId}
          data-work-comment
          rows={1}
          placeholder="Write a comment"
          value={body}
          onChange={(e) => setBody(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              void send();
            } else if (e.key === "Escape") {
              // Back to the page's keys; what was typed stays.
              e.currentTarget.blur();
            }
          }}
          className="max-h-60 min-h-8 min-w-0 flex-1 resize-none bg-transparent py-1 text-ui text-foreground [field-sizing:content] placeholder:text-muted-foreground focus:outline-none focus-visible:outline-none"
        />
        <Button variant="ghost" size="sm" onClick={() => void send()} loading={busy} disabled={!body.trim()}>
          Send
        </Button>
      </div>
      <WriteError message={error} onDismiss={clearError} />
    </div>
  );
}
