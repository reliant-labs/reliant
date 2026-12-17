// Copyright (c) 2026 Reliant Labs

/**
 * What GTM's workflows remember about a contact (GtmContact.work_attempts,
 * the work ledger): a workflow that failed on them is shown with how often,
 * and one that stopped trying (BLOCKED) can be told to try again (a
 * person's ResetWorkAttempt). A contact found to duplicate an older one when
 * source keys became unique says so, for a person to merge.
 */

import Badge from "@/components/forge-ui/badge";
import { GtmWorkState, GtmWorkSubjectKind, type GtmContact, type GtmWorkAttempt } from "@/gen/reliant/v1/gtm_prospects_pb";
import { useResetWorkAttempt } from "@/hooks/gtm-service-hooks_gen";
import { toast } from "@/lib/toast-manager";

import { useGtmOrgId } from "../shared/GtmShell";
import { useGtmWriteError } from "../shared/writes";

/** A workflow key as a person reads it: "teardown-outreach" is "Teardown outreach". */
export function workflowLabel(key: string): string {
  const words = key.replace(/-/g, " ").trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/** The badge a ledger row earns, or null when there is nothing to tell a person. */
export function workAttemptBadge(w: GtmWorkAttempt): { label: string; variant: "error" | "warning"; title: string } | null {
  const name = workflowLabel(w.workflowKey);
  const why = w.lastError ? `Last error: ${w.lastError}` : "";
  if (w.state === GtmWorkState.BLOCKED) {
    return { label: `${name}: blocked`, variant: "error", title: `${name} stopped trying after ${w.attempts} failed ${w.attempts === 1 ? "run" : "runs"}. ${why}`.trim() };
  }
  if (w.state === GtmWorkState.FAILED && w.attempts > 0) {
    return { label: `${name}: tried ${w.attempts}×`, variant: "warning", title: `${name} failed on this contact ${w.attempts === 1 ? "once" : `${w.attempts} times`}. ${why}`.trim() };
  }
  return null;
}

export function WorkAttemptBadges({ contact }: { contact: GtmContact }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const reset = useResetWorkAttempt({
    onSuccess: (_, req) => toast.success(`${workflowLabel(req.workflowKey ?? "")} may try ${contact.name || contact.email} again`),
    onError,
  });
  const rows = contact.workAttempts.map((w) => ({ w, badge: workAttemptBadge(w) })).filter((r) => r.badge);
  if (rows.length === 0 && !contact.sourceRefDuplicateOf) return null;
  return (
    <>
      {contact.sourceRefDuplicateOf && (
        <span title={`Another contact (${contact.sourceRefDuplicateOf}) has the same source and source reference. Merge them by hand, then delete this one.`}>
          <Badge label="Possible duplicate" variant="warning" size="sm" />
        </span>
      )}
      {rows.map(({ w, badge }) => (
        <span key={w.workflowKey} className="inline-flex items-center gap-1" title={badge!.title}>
          <Badge label={badge!.label} variant={badge!.variant} size="sm" />
          {w.state === GtmWorkState.BLOCKED && (
            <button
              type="button"
              className="rounded-sm text-xs text-ink-muted underline-offset-2 hover:text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
              disabled={reset.isPending}
              onClick={() => reset.mutate({ orgId, workflowKey: w.workflowKey, subjectKind: GtmWorkSubjectKind.CONTACT, subjectId: contact.id })}
            >
              Try again
            </button>
          )}
        </span>
      ))}
    </>
  );
}
