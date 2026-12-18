// Copyright (c) 2025 Reliant Labs

/**
 * The typed activity stream (ActivityService), as rows: who did what to which
 * object, where, and through what — newest first, a page at a time.
 *
 * One component for both places it is read: the console's Activity page (the
 * project's feed) and an object's History (pre-filtered to one target, e.g. an
 * issue's triage trail). Phrasing is activityText.ts; this is layout.
 */

import type { ReactNode } from "react";
import { Bot, Database, HardDrive, User } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { useActivity } from "@/hooks/observability-queries";
import { cn } from "@/lib/utils";
import type { ActivityEvent, ActivityFilters } from "@/services/controlPlane/observability/activityApi";
import type { DeliveryScope } from "@/services/controlPlane/observability/deliveryTypes";

import { formatAgo, formatWhen } from "../Observability/format";
import { ObsError, ObsLoadingRows } from "../Observability/ObsStates";
import { activitySentence, activityText, ENV_IN_SENTENCE, targetKindLabel, verbLabel } from "./activityText";
import type { ActivityRowPart } from "./activityUrl-model";
/** The storage browser's feed lines: a bucket opened, a file downloaded. */
const STORAGE_VERBS: ReadonlySet<string> = new Set(["open_bucket", "download_object"]);

/**
 * A part of the sentence that filters the feed by it: the same text at rest,
 * underlined on hover and focus. Without `onFilter`, plain text.
 */
function Filterable({ part, title, className, onFilter, children }: { part: ActivityRowPart; title: string; className?: string; onFilter?: (part: ActivityRowPart) => void; children: ReactNode }) {
  if (!onFilter) return <span className={className}>{children}</span>;
  return (
    <button
      type="button"
      onClick={() => onFilter(part)}
      title={title}
      className={cn("inline rounded-sm decoration-ink-muted underline-offset-2 hover:underline focus-visible:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring", className)}
      data-testid={`activity-filter-${part}`}
    >
      {children}
    </button>
  );
}

/**
 * One event, on one line: its icon, `mark` (what it is from, where the feed
 * spans several apps: the blended Activity page's app column, a fixed width
 * so the marks line up), the sentence (its channel muted at the end), then
 * its time. A second line only for the facts worth a glance (rows, duration,
 * the statement's hash), never for the channel alone. `tag` sits before the
 * time (an org-wide event in a feed with no app column). `onFilter`: its
 * actor, action and object are buttons that narrow the feed to them (the
 * audit log's click to filter).
 *
 * `folded`: the same event in other apps, shown as this one row (the blended
 * page's fold). Display-only: the facts are those every one of them has, and
 * a click on the object filters by the object's kind when their ids differ,
 * so the filter keeps all of them.
 */
export function ActivityRow({
  event,
  now = Date.now(),
  mark,
  tag,
  folded = [],
  onFilter,
}: {
  event: ActivityEvent;
  now?: number;
  mark?: ReactNode;
  tag?: ReactNode;
  folded?: readonly ActivityEvent[];
  onFilter?: (part: ActivityRowPart, event: ActivityEvent) => void;
}) {
  const t = activityText(event);
  const others = folded.map(activityText);
  const facts = t.facts.filter((fact) => others.every((other) => other.facts.includes(fact)));
  const via = others.every((other) => other.via === t.via) ? t.via : "";
  // One object's id across the fold, or none: then the object filter is its kind's.
  const oneTarget = folded.every((other) => other.target.id === event.target.id);
  const filtered = oneTarget ? event : { ...event, target: { ...event.target, id: "" } };
  const Icon = STORAGE_VERBS.has(event.verb) ? HardDrive : ENV_IN_SENTENCE.has(event.verb) ? Database : event.actor.kind === "user" ? User : Bot;
  const filter = onFilter ? (part: ActivityRowPart) => onFilter(part, filtered) : undefined;
  const kind = targetKindLabel(event.target.kind).toLowerCase();
  return (
    <li className="flex items-start gap-3 px-4 py-2" data-testid={`activity-${event.id}`} data-verb={event.verb} data-folded={folded.length || undefined} aria-label={activitySentence(event)}>
      <Icon className="mt-0.5 h-4 w-4 shrink-0 text-ink-muted" aria-hidden="true" />
      {mark !== undefined && (
        <div className="flex min-h-5 w-36 shrink-0 items-center" data-testid="activity-mark">
          {mark}
        </div>
      )}
      <div className="min-w-0 flex-1 space-y-0.5">
        <p className="text-ui text-ink">
          <Filterable part="actor" title={`Only ${t.actor}'s activity`} className="font-medium" onFilter={filter}>
            {t.actor}
          </Filterable>{" "}
          <Filterable part="verb" title={`Only “${verbLabel(event.verb)}”`} onFilter={filter}>
            {t.action}
          </Filterable>{" "}
          <Filterable part="target" title={filtered.target.id ? `Only this ${kind}` : `Only ${kind}s`} className="font-medium" onFilter={filter}>
            {t.object}
          </Filterable>
          {t.tail && (t.tail.startsWith(":") ? <span className="text-ink">{t.tail}</span> : <> {t.tail}</>)}
          {event.env?.name && !ENV_IN_SENTENCE.has(event.verb) && <span className="text-ink-muted"> in {event.env.name}</span>}
          {via && (
            <span className="text-ink-muted" data-testid="activity-via">
              {" "}
              · {via}
            </span>
          )}
        </p>
        {facts.length > 0 && (
          <p className="flex flex-wrap gap-x-2 text-meta text-ink-muted" data-testid="activity-facts">
            {facts.map((fact) => (
              <span key={fact} className="font-mono">
                {fact}
              </span>
            ))}
          </p>
        )}
      </div>
      {tag}
      <time className="min-w-14 shrink-0 pt-px text-right text-meta tabular-nums text-ink-muted" dateTime={new Date(event.atMs).toISOString()} title={formatWhen(event.atMs, now)}>
        {formatAgo(event.atMs, now)}
      </time>
    </li>
  );
}

export function ActivityFeed({
  scope,
  target,
  filters,
  onFilter,
  subject,
  empty,
  testId = "activity-feed",
}: {
  scope: DeliveryScope | null;
  /** One object's history; absent: the scope's whole feed. */
  target?: { kind: string; id: string };
  /** The audit log's filters (activityUrl-model.ts), sent with every page. */
  filters?: ActivityFilters;
  /** Click to filter: a row's actor, action or object narrows the feed to it. */
  onFilter?: (part: ActivityRowPart, event: ActivityEvent) => void;
  subject: string;
  /** What to say when nothing happened (or, filtered, when nothing matches). */
  empty: string;
  testId?: string;
}) {
  const feed = useActivity(scope, target ? { ...filters, targetKind: target.kind, targetId: target.id } : (filters ?? {}));
  const events = feed.data?.pages.flatMap((page) => page.events) ?? [];
  if (feed.isLoading) return <ObsLoadingRows rows={3} testId={`${testId}-loading`} />;
  if (feed.error && !feed.data) {
    return (
      <div className="p-4">
        <ObsError error={feed.error} subject={subject} onRetry={() => void feed.refetch()} retrying={feed.isFetching} />
      </div>
    );
  }
  if (events.length === 0) {
    return (
      <p className="px-4 py-5 text-sm text-ink-muted" data-testid={`${testId}-empty`}>
        {empty}
      </p>
    );
  }
  return (
    <div data-testid={testId}>
      <ol className="divide-y divide-border-subtle">
        {events.map((event) => (
          <ActivityRow key={event.id} event={event} onFilter={onFilter} />
        ))}
      </ol>
      {feed.hasNextPage && (
        <div className="border-t border-border-subtle px-4 py-2">
          <Button variant="ghost" size="sm" onClick={() => void feed.fetchNextPage()} loading={feed.isFetchingNextPage} data-testid={`${testId}-more`}>
            Show older
          </Button>
        </div>
      )}
    </div>
  );
}
