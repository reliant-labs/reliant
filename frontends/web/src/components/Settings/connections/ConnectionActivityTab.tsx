// Copyright (c) 2026 Reliant Labs

/**
 * A connection's Activity tab: its use log (ListConnectionEvents), newest
 * first, 25 to a page. Each row: when, what happened (and its outcome), the
 * request's method, host and HTTP status, who or what it was for (a workflow
 * version, or a person's agent chat), the run, and why a use was refused.
 *
 * A request's path and query are never recorded, so they are never shown:
 * only its method and host. A request refused for its host
 * (`host_not_allowed`) was never sent: its row shows the host it was aimed
 * at, marked refused, and no status.
 *
 * Filters: kind, since, and one run. Every member may open it; the server
 * answers a connection's administrators with every row and anyone else with
 * their own, and the tab says which the viewer is reading.
 */

import { useState, type FormEvent } from "react";

import {
  EVENT_KIND_OPTIONS,
  NO_USE_LOG_FILTERS,
  eventKindLabel,
  reasonLabel,
  shortDigest,
  useConnectionUseLog,
  workflowLabel,
  type ConnectionUseEvent,
  type UseLogFilters,
} from "@/hooks/connection-access-queries";
import { connectionErrorMessage, type Connection } from "@/hooks/connection-queries";
import { formatAbsoluteTime, formatRelativeTime } from "@/lib/relativeTime";
import { cn } from "@/lib/utils";
import Button from "../../forge-ui/button";
import Card from "../../forge-ui/card";
import { RunLink } from "./RunLink";
import { Reveal, revealHiddenText } from "./WorkflowDigestReview";

const SINCE_OPTIONS: ReadonlyArray<{ value: string; label: string; ms: number | null }> = [
  { value: "", label: "Any time", ms: null },
  { value: "1h", label: "Last hour", ms: 3_600_000 },
  { value: "24h", label: "Last 24 hours", ms: 86_400_000 },
  { value: "7d", label: "Last 7 days", ms: 7 * 86_400_000 },
  { value: "30d", label: "Last 30 days", ms: 30 * 86_400_000 },
];

const fieldClass =
  "h-8 min-w-0 rounded-md border border-border bg-background px-2 text-ui text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** A request refused because its host is not on the allowed list: never sent, its host kept by the audit. */
export function refusedHost(event: ConnectionUseEvent): boolean {
  return event.reason === "host_not_allowed" && !!event.host;
}

/** The kinds that are a use of the credential (as opposed to a change of who may use it). */
const USE_KINDS = new Set(["sent", "used", "denied"]);

/**
 * Who or what a use was for: a workflow version's name (the workflow's own
 * words, never re-cased), or a phrase made here ("Your agent chat").
 */
export function forWhom(
  event: ConnectionUseEvent,
  personName: (userId: string) => string | undefined,
): { text: string; generated: boolean } {
  if (event.principal) return { text: workflowLabel(event.principal), generated: false };
  const name = event.userId ? personName(event.userId) : undefined;
  // A use with no workflow version is a person's own agent chat; a grant change is a person's act.
  if (USE_KINDS.has(event.kind)) {
    if (name === "you") return { text: "Your agent chat", generated: true };
    return name ? { text: `${name}'s agent chat`, generated: false } : { text: "A member's agent chat", generated: true };
  }
  if (name === "you") return { text: "You", generated: true };
  if (name) return { text: name, generated: false };
  return event.actor === "worker" ? { text: "A workflow", generated: true } : { text: event.actor || "—", generated: false };
}

/** As it reads after "For": a phrase made here starts lower case; a name keeps its own case. */
export function afterFor(who: { text: string; generated: boolean }): string {
  return who.generated ? who.text.charAt(0).toLowerCase() + who.text.slice(1) : who.text;
}

function outcomeTone(event: ConnectionUseEvent): "danger" | "neutral" {
  return event.outcome === "denied" || event.outcome === "error" || event.kind === "denied" ? "danger" : "neutral";
}

function statusClass(status: number): string {
  if (status >= 500) return "text-destructive-ink";
  if (status >= 400) return "text-warning-ink";
  return "text-foreground";
}

export function ConnectionActivityTab({
  connection,
  connectionName,
  canAdminister,
  personName,
}: {
  connection: Connection;
  connectionName: string;
  /** The viewer administers it: the server answers with every row, not just theirs. */
  canAdminister: boolean;
  personName: (userId: string) => string | undefined;
}) {
  const [filters, setFilters] = useState<UseLogFilters>(NO_USE_LOG_FILTERS);
  const [since, setSince] = useState("");
  const [runDraft, setRunDraft] = useState("");
  // Page tokens, newest page first: tokens[i] reads page i.
  const [tokens, setTokens] = useState<string[]>([""]);
  const page = tokens.length - 1;
  const log = useConnectionUseLog(connection, filters, tokens[page]);

  const applyFilters = (next: UseLogFilters) => {
    setFilters(next);
    setTokens([""]);
  };
  const onRunSubmit = (event: FormEvent) => {
    event.preventDefault();
    applyFilters({ ...filters, runId: runDraft.trim() });
  };
  const filtered = filters.kinds.length > 0 || filters.sinceMs !== null || filters.runId !== "";

  const events = log.data?.events ?? [];
  const nextToken = log.data?.nextPageToken ?? "";
  const whom = (event: ConnectionUseEvent) => forWhom(event, personName);
  const who = (event: ConnectionUseEvent) => whom(event).text;

  return (
    <div className="space-y-3" data-testid="connection-activity">
      <p className="text-meta text-muted-foreground">
        {canAdminister ? `Every use of ${connectionName}, kept for 400 days.` : `Your own uses of ${connectionName}. Its admins see everyone's.`} Requests show
        the method and host only: paths and queries are never recorded.
      </p>

      <div className="flex flex-wrap items-end gap-2" role="group" aria-label="Filter activity">
        <label className="flex flex-col gap-1 text-meta text-muted-foreground">
          Kind
          <select
            className={fieldClass}
            value={filters.kinds[0] ?? ""}
            onChange={(e) => applyFilters({ ...filters, kinds: e.target.value ? [e.target.value] : [] })}
            aria-label="Kind"
          >
            <option value="">All kinds</option>
            {EVENT_KIND_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </label>
        <label className="flex flex-col gap-1 text-meta text-muted-foreground">
          Since
          <select
            className={fieldClass}
            value={since}
            onChange={(e) => {
              const option = SINCE_OPTIONS.find((o) => o.value === e.target.value) ?? SINCE_OPTIONS[0];
              setSince(option.value);
              applyFilters({ ...filters, sinceMs: option.ms === null ? null : Date.now() - option.ms });
            }}
            aria-label="Since"
          >
            {SINCE_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </label>
        <form className="flex flex-col gap-1 text-meta text-muted-foreground" onSubmit={onRunSubmit}>
          <label htmlFor={`activity-run-${connection.id}`}>Run</label>
          <input
            id={`activity-run-${connection.id}`}
            className={cn(fieldClass, "w-44 font-mono")}
            value={runDraft}
            onChange={(e) => setRunDraft(e.target.value)}
            onBlur={() => runDraft.trim() !== filters.runId && applyFilters({ ...filters, runId: runDraft.trim() })}
            placeholder="Run id"
            spellCheck={false}
          />
        </form>
        {filtered && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              setSince("");
              setRunDraft("");
              applyFilters(NO_USE_LOG_FILTERS);
            }}
          >
            Clear filters
          </Button>
        )}
      </div>

      {log.isLoading ? (
        <p className="text-ui text-muted-foreground" role="status">
          Loading activity…
        </p>
      ) : log.isError ? (
        <Card padding="md" role="alert">
          <p className="text-ui font-medium text-foreground">Could not load the activity of {connectionName}.</p>
          <p className="mt-1 text-ui text-muted-foreground">{connectionErrorMessage(log.error)}</p>
          <Button className="mt-3" variant="outline" size="sm" onClick={() => void log.refetch()}>
            Try again
          </Button>
        </Card>
      ) : events.length === 0 ? (
        <Card padding="md" data-testid="activity-empty">
          <p className="text-ui text-foreground">{filtered ? "Nothing matches these filters." : `${connectionName} has not been used yet.`}</p>
          {!filtered && <p className="mt-1 text-ui text-muted-foreground">Each request sent with it, and each refused use, shows here.</p>}
        </Card>
      ) : (
        <>
          {/* Wide: a table. */}
          <div className="hidden overflow-x-auto rounded-md border border-border sm:block">
            <table className="w-full text-left text-meta" aria-label={`Activity of ${connectionName}`}>
              <thead className="border-b border-border text-muted-foreground">
                <tr>
                  <th scope="col" className="px-3 py-2 font-medium">Time</th>
                  <th scope="col" className="px-3 py-2 font-medium">Event</th>
                  <th scope="col" className="px-3 py-2 font-medium">Method</th>
                  <th scope="col" className="px-3 py-2 font-medium">Host</th>
                  <th scope="col" className="px-3 py-2 font-medium">Status</th>
                  <th scope="col" className="px-3 py-2 font-medium">For</th>
                  <th scope="col" className="px-3 py-2 font-medium">Run</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border/60">
                {events.map((event) => (
                  <tr key={event.id} data-testid={`event-${event.id}`} className="align-top">
                    <td className="whitespace-nowrap px-3 py-2 text-muted-foreground" title={event.at ? formatAbsoluteTime(event.at) : undefined}>
                      {event.at ? formatRelativeTime(event.at) : "—"}
                    </td>
                    <td className="px-3 py-2 text-foreground">
                      <span className="whitespace-nowrap">
                        <EventKind event={event} />
                      </span>
                      {event.reason && <span className="mt-0.5 block text-muted-foreground">{reasonLabel(event.reason)}</span>}
                    </td>
                    <td className="px-3 py-2 font-mono text-foreground">{event.method || "—"}</td>
                    <td
                      className={cn("max-w-40 truncate whitespace-nowrap px-3 py-2 font-mono", refusedHost(event) ? "text-destructive-ink" : "text-foreground")}
                      title={refusedHost(event) ? `${event.host}: refused, not one of the allowed hosts` : event.host || undefined}
                      data-testid={`event-host-${event.id}`}
                    >
                      {event.host || "—"}
                      {refusedHost(event) && <span className="sr-only"> (refused)</span>}
                    </td>
                    <td className={cn("px-3 py-2 font-mono tabular-nums", statusClass(event.httpStatus))}>{event.httpStatus || "—"}</td>
                    <td className="max-w-44 px-3 py-2 text-foreground">
                      <span className="block truncate" title={revealHiddenText(who(event))}>
                        <Reveal text={who(event)} />
                      </span>
                      {event.principal?.digest && (
                        <code className="font-mono text-muted-foreground" title={event.principal.digest}>
                          {shortDigest(event.principal.digest)}
                        </code>
                      )}
                    </td>
                    <td className="px-3 py-2">
                      <RunLink runId={event.runId} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {/* Narrow: one block per event. */}
          <ul className="divide-y divide-border/60 rounded-md border border-border sm:hidden" aria-label={`Activity of ${connectionName}`}>
            {events.map((event) => (
              <li key={event.id} className="space-y-1 px-3 py-2.5 text-meta" data-testid={`event-card-${event.id}`}>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-ui text-foreground">
                    <EventKind event={event} />
                  </span>
                  <span className="text-muted-foreground" title={event.at ? formatAbsoluteTime(event.at) : undefined}>
                    {event.at ? formatRelativeTime(event.at) : ""}
                  </span>
                </div>
                {(event.method || event.host) && (
                  <p className="break-all font-mono text-foreground">
                    {event.method} <span className={cn(refusedHost(event) && "text-destructive-ink")}>{event.host}</span>
                    {refusedHost(event) && <span className="ml-2 font-sans text-destructive-ink">refused</span>}
                    {event.httpStatus ? <span className={cn("ml-2 tabular-nums", statusClass(event.httpStatus))}>{event.httpStatus}</span> : null}
                  </p>
                )}
                <p className="text-muted-foreground">
                  For <Reveal text={afterFor(whom(event))} />
                  {event.principal?.digest ? ` · ${shortDigest(event.principal.digest)}` : ""}
                </p>
                {event.reason && <p className="text-muted-foreground">{reasonLabel(event.reason)}</p>}
                {event.runId && (
                  <p className="flex items-center gap-1 text-muted-foreground">
                    Run <RunLink runId={event.runId} />
                  </p>
                )}
              </li>
            ))}
          </ul>
        </>
      )}

      {(page > 0 || nextToken) && (
        <nav className="flex items-center justify-between gap-2" aria-label="Activity pages">
          <Button variant="outline" size="sm" disabled={page === 0 || log.isFetching} onClick={() => setTokens((t) => t.slice(0, -1))}>
            Newer
          </Button>
          <span className="text-meta text-muted-foreground">Page {page + 1}</span>
          <Button variant="outline" size="sm" disabled={!nextToken || log.isFetching} onClick={() => setTokens((t) => [...t, nextToken])}>
            Older
          </Button>
        </nav>
      )}
    </div>
  );
}

function EventKind({ event }: { event: ConnectionUseEvent }) {
  const tone = outcomeTone(event);
  return (
    <span className="inline-flex items-center gap-1.5">
      <span aria-hidden="true" className={cn("size-2 shrink-0 rounded-full", tone === "danger" ? "bg-destructive" : "bg-foreground/30")} />
      {eventKindLabel(event.kind)}
      {event.outcome && event.outcome !== event.kind && <span className="text-muted-foreground">· {event.outcome}</span>}
    </span>
  );
}
