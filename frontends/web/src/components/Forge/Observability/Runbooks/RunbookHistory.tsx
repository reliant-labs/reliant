// Copyright (c) 2026 Reliant Labs

/**
 * A hosted page's history: every revision, newest first, with who wrote it,
 * its note, its trust and what it changed against the one before. Any earlier
 * revision can be read, and made current again (Revert): a revert is a new
 * revision with the old content, and a revert to a reviewed revision carries
 * its review, since the content is the one its reviewer pinned.
 */

import { useState } from "react";
import { Eye, GitCompare, RotateCcw } from "lucide-react";

import Button from "@/components/forge-ui/button";
import type { RunbookRevision } from "@/services/controlPlane/observability/runbooksApi";
import { cn } from "@/lib/utils";

import { formatAgo, formatWhen } from "../format";
import { ObsLoadingRows } from "../ObsStates";
import { AuthorLine, TrustBadge } from "./RunbookBits";
import { diffCounts, diffDocuments, type DiffLine } from "./runbookModel";

const LINE_TONE: Record<DiffLine["kind"], string> = {
  added: "bg-success-surface text-success-ink",
  removed: "bg-danger-surface text-danger-ink",
  same: "text-ink-muted",
};
const SIGN: Record<DiffLine["kind"], string> = { added: "+", removed: "-", same: " " };

/** A line diff, one row per line. */
export function DiffView({ lines, testId = "runbook-diff" }: { lines: readonly DiffLine[]; testId?: string }) {
  if (lines.every((l) => l.kind === "same")) return <p className="text-xs text-ink-muted" data-testid={`${testId}-none`}>No change to the document.</p>;
  return (
    <pre className="max-h-96 overflow-auto rounded-md border border-border/60 bg-surface-sunken py-2 text-xs leading-relaxed" data-testid={testId}>
      {lines.map((line, i) => (
        <span key={i} className={cn("block whitespace-pre-wrap px-3 font-mono", LINE_TONE[line.kind])} data-diff={line.kind}>
          {SIGN[line.kind]} {line.text}
        </span>
      ))}
    </pre>
  );
}

export interface RunbookHistoryProps {
  revisions: RunbookRevision[] | undefined;
  loading: boolean;
  error: boolean;
  hasNextPage?: boolean;
  /** The page's current revision id. */
  currentId: string;
  /** The revision on screen (an earlier one being read, else the current). */
  shownId: string;
  onRead: (revisionId: string) => void;
  /** Absent: reverting is not offered (an archived page, a read-only console). */
  onRevert?: (revision: RunbookRevision) => void;
}

export function RunbookHistory({ revisions, loading, error, hasNextPage, currentId, shownId, onRead, onRevert }: RunbookHistoryProps) {
  const [comparing, setComparing] = useState<string | null>(null);
  if (loading) return <ObsLoadingRows rows={3} testId="runbook-history-loading" />;
  if (error || !revisions) return <p className="px-4 py-3 text-xs text-danger-ink">The history didn&apos;t load.</p>;
  const now = Date.now();
  return (
    <ol className="divide-y divide-border-subtle" data-testid="runbook-history">
      {revisions.map((rev, i) => {
        const previous = revisions[i + 1];
        const current = rev.id === currentId;
        const predecessorLoaded = !!previous || (!hasNextPage && rev.number === 1);
        const lines = comparing === rev.id && predecessorLoaded ? diffDocuments(previous?.content ?? "", rev.content) : null;
        const counts = previous ? diffCounts(diffDocuments(previous.content, rev.content)) : null;
        const reverted = rev.revertedFromRevisionId ? revisions.find((r) => r.id === rev.revertedFromRevisionId) : undefined;
        return (
          <li key={rev.id} className="space-y-1.5 px-4 py-2.5" data-testid={`runbook-revision-${rev.number}`} data-current={current} data-shown={rev.id === shownId}>
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs">
              <span className="font-mono font-medium text-ink">#{rev.number}</span>
              <TrustBadge trust={rev.trust} />
              {current && <span className="text-ink-muted">current</span>}
              <span className="text-ink-muted" title={formatWhen(rev.createdMs, now)}>
                {formatAgo(rev.createdMs, now)}
              </span>
              {counts && (
                <span className="tabular-nums" aria-label={`${counts.added} lines added, ${counts.removed} removed`}>
                  <span className="text-success-ink">+{counts.added}</span> <span className="text-danger-ink">−{counts.removed}</span>
                </span>
              )}
            </div>
            <p className="text-xs text-ink-muted">
              <AuthorLine author={rev.author} />
              {rev.revertedFromRevisionId && <span> · reverted to #{reverted?.number ?? "an earlier revision"}</span>}
            </p>
            {rev.message && <p className="break-words text-xs text-ink">{rev.message}</p>}
            <div className="flex flex-wrap gap-1">
              <Button
                variant="ghost"
                size="xs"
                leftIcon={<GitCompare className="h-3 w-3" />}
                onClick={() => setComparing(comparing === rev.id ? null : rev.id)}
                aria-expanded={comparing === rev.id}
                data-testid={`runbook-revision-diff-${rev.number}`}
              >
                {comparing === rev.id ? "Hide changes" : "Changes"}
              </Button>
              {rev.id !== shownId && (
                <Button variant="ghost" size="xs" leftIcon={<Eye className="h-3 w-3" />} onClick={() => onRead(rev.id)} data-testid={`runbook-revision-read-${rev.number}`}>
                  Read
                </Button>
              )}
              {!current && onRevert && (
                <Button variant="ghost" size="xs" leftIcon={<RotateCcw className="h-3 w-3" />} onClick={() => onRevert(rev)} data-testid={`runbook-revision-revert-${rev.number}`}>
                  Revert to this
                </Button>
              )}
            </div>
            {comparing === rev.id && !predecessorLoaded && <p>Load more history to compare with the preceding revision.</p>}
            {lines && <DiffView lines={lines} testId={`runbook-revision-changes-${rev.number}`} />}
          </li>
        );
      })}
    </ol>
  );
}
