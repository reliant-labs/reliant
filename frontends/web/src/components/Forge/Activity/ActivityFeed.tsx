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
 * One event. `tag` names what it is from where the feed spans several (the
 * blended Activity page's app tag). `onFilter`: its actor, action and object
 * are buttons that narrow the feed to them (the audit log's click to filter).
 */
export function ActivityRow({ event, now = Date.now(), tag, onFilter }: { event: ActivityEvent; now?: number; tag?: ReactNode; onFilter?: (part: ActivityRowPart, event: ActivityEvent) => void }) {
  const t = activityText(event);
  const Icon = STORAGE_VERBS.has(event.verb) ? HardDrive : ENV_IN_SENTENCE.has(event.verb) ? Database : event.actor.kind === "user" ? User : Bot;
  const filter = onFilter ? (part: ActivityRowPart) => onFilter(part, event) : undefined;
  return (
    <li className="flex items-start gap-3 px-4 py-2.5" data-testid={`activity-${event.id}`} data-verb={event.verb} aria-label={activitySentence(event)}>
      <Icon className="mt-0.5 h-4 w-4 shrink-0 text-ink-muted" aria-hidden="true" />
      <div className="min-w-0 flex-1 space-y-0.5">
        <p className="text-sm text-ink">
          <Filterable part="actor" title={`Only ${t.actor}'s activity`} className="font-medium" onFilter={filter}>
            {t.actor}
          </Filterable>{" "}
          <Filterable part="verb" title={`Only “${verbLabel(event.verb)}”`} onFilter={filter}>
            {t.action}
          </Filterable>{" "}
          <Filterable part="target" title={event.target.id ? `Only this ${targetKindLabel(event.target.kind).toLowerCase()}` : `Only ${targetKindLabel(event.target.kind).toLowerCase()}s`} className="font-medium" onFilter={filter}>
            {t.object}
          </Filterable>
          {t.tail && (t.tail.startsWith(":") ? <span className="text-ink">{t.tail}</span> : <> {t.tail}</>)}
          {event.env?.name && !ENV_IN_SENTENCE.has(event.verb) && <span className="text-ink-muted"> in {event.env.name}</span>}
        </p>
        {(t.facts.length > 0 || t.via) && (
          <p className="flex flex-wrap gap-x-2 text-xs text-ink-muted" data-testid="activity-facts">
            {t.facts.map((fact) => (
              <span key={fact} className="font-mono">
                {fact}
              </span>
            ))}
            {t.via && <span>{t.via}</span>}
          </p>
        )}
      </div>
      {tag}
      <time className="min-w-14 shrink-0 text-right text-xs tabular-nums text-ink-muted" dateTime={new Date(event.atMs).toISOString()} title={formatWhen(event.atMs, now)}>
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
      <ol className="divide-y divide-border/60">
        {events.map((event) => (
          <ActivityRow key={event.id} event={event} onFilter={onFilter} />
        ))}
      </ol>
      {feed.hasNextPage && (
        <div className="border-t border-border/60 px-4 py-2">
          <Button variant="ghost" size="sm" onClick={() => void feed.fetchNextPage()} loading={feed.isFetchingNextPage} data-testid={`${testId}-more`}>
            Show older
          </Button>
        </div>
      )}
    </div>
  );
}
