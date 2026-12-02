// Copyright (c) 2026 Reliant Labs

/**
 * The positioning's history (ListPositioningRevisions): what the latest
 * revision changed against the one before it, line by line, and every
 * recorded revision with who wrote it. Restoring one is a person's act that
 * writes it back as a NEW revision (RestorePositioningRevision) on the
 * revision on screen; it never rewinds, so the agent's draft stays in the
 * history. Revisions written before the history existed are not in it.
 */

import { diffLines } from "diff";
import { Bot, RotateCcw, UserRound } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Tag from "@/components/forge-ui/tag";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmBusinessType, type GtmPositioning, type GtmPositioningRevision } from "@/gen/reliant/v1/gtm_pb";
import { useListPositioningRevisions, useRestorePositioningRevision } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { businessModelLabel, businessTypeLabel, formatDay } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

/** How many recorded revisions the history lists. */
const REVISIONS_PAGE = 20;

/** "Drafted by agent": the latest revision is an agent's. */
export function DraftedByAgentTag() {
  return <Tag icon={<Bot className="size-3" aria-hidden="true" />}>Drafted by agent</Tag>;
}

/** Who wrote a revision; an agent's that changed a person's fields says who said yes in the chat. */
function WrittenBy({ revision: r }: { revision: GtmPositioningRevision }) {
  if (r.actorKind !== GtmActorKind.AGENT) return <Tag icon={<UserRound className="size-3" aria-hidden="true" />}>Person</Tag>;
  return <Tag icon={<Bot className="size-3" aria-hidden="true" />}>{r.confirmedByPerson ? `Agent, confirmed by ${r.actorUserId} in chat` : "Agent"}</Tag>;
}

/** The record as lines, so one diff covers every field. */
function asLines(r: GtmPositioningRevision): string {
  const type = r.businessType === GtmBusinessType.UNSPECIFIED ? "Not set" : businessTypeLabel(r.businessType);
  const models = r.businessModels.length ? r.businessModels.map(businessModelLabel).join(", ") : "Not set";
  return `${r.positioningMd.trimEnd()}\n\nAudiences: ${r.audiences.join(", ") || "None"}\nBusiness type: ${type}\nBusiness models: ${models}\n`;
}

/** The latest revision against the one before it. */
function RevisionDiff({ current, previous }: { current: GtmPositioningRevision; previous: GtmPositioningRevision }) {
  const parts = diffLines(asLines(previous), asLines(current));
  return (
    <pre className="max-h-80 overflow-auto rounded-md border border-border bg-surface-muted p-3 text-xs leading-relaxed" data-testid="gtm-positioning-diff">
      {parts.flatMap((p, i) =>
        p.value
          .replace(/\n$/, "")
          .split("\n")
          .map((line, j) => {
            const sign = p.added ? "+" : p.removed ? "-" : " ";
            const tone = p.added ? "bg-success-surface text-success-ink" : p.removed ? "bg-danger-surface text-danger-ink line-through" : "text-ink-muted";
            return (
              <span key={`${i}-${j}`} className={`block whitespace-pre-wrap ${tone}`} data-diff={p.added ? "added" : p.removed ? "removed" : "same"}>
                {sign} {line}
              </span>
            );
          }),
      )}
    </pre>
  );
}

export function PositioningHistory({ positioning }: { positioning: GtmPositioning | undefined }) {
  const orgId = useGtmOrgId();
  const revisionsQ = useListPositioningRevisions({ orgId, pageSize: REVISIONS_PAGE }, { enabled: !!orgId && (positioning?.revision ?? 0) > 0 });
  const onError = useGtmWriteError();
  const restore = useRestorePositioningRevision({ onError });
  const revisions = revisionsQ.data?.revisions ?? [];
  if (!positioning || positioning.revision === 0 || revisions.length === 0) return null;
  const [latest, previous] = revisions;
  const current = latest.revision === positioning.revision ? latest : undefined;

  return (
    <section aria-labelledby="gtm-positioning-history" className="mt-6 space-y-3 border-t border-border pt-4">
      <h3 id="gtm-positioning-history" className="text-sm font-semibold text-ink">
        History
      </h3>
      {current && previous ? (
        <div className="space-y-1.5">
          <p className="text-xs text-ink-muted">
            What revision {current.revision} changed{current.actorKind === GtmActorKind.AGENT ? ", drafted by an agent" : ""}, against revision {previous.revision}:
          </p>
          <RevisionDiff current={current} previous={previous} />
        </div>
      ) : null}
      <ul className="divide-y divide-border text-sm" aria-label="Positioning revisions">
        {revisions.map((r) => (
          <li key={r.revision} className="flex flex-wrap items-center gap-2 py-2">
            <span className="font-medium text-ink">Revision {r.revision}</span>
            <WrittenBy revision={r} />
            <span className="text-xs text-ink-muted">
              {r.actorUserId}, {formatDay(r.createdAt)}
              {r.restoredFromRevision ? ` (restored revision ${r.restoredFromRevision})` : ""}
            </span>
            {r.revision === positioning.revision ? (
              <span className="ml-auto text-xs text-ink-muted">Current</span>
            ) : (
              <Button
                className="ml-auto"
                variant="ghost"
                size="xs"
                leftIcon={<RotateCcw />}
                loading={restore.isPending && restore.variables?.revision === r.revision}
                disabled={restore.isPending}
                aria-label={`Restore revision ${r.revision}`}
                onClick={() => restore.mutate({ orgId, revision: r.revision, expectedRevision: positioning.revision })}
              >
                Restore
              </Button>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}
