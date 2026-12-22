// Copyright (c) 2026 Reliant Labs

/**
 * One row of a result, beside the table it was picked from: the admin actions
 * its list's subject has (`x-forge-row-subject`), then all of its fields.
 *
 * An action opens the same dialog as from a data-browser row, prefilled from
 * this one (RowActionDialog.tsx): its form says why it can't run, asks for
 * the same confirmation and waits for the same approval. Every action of the
 * subject is listed, one the viewer can't run with the reason.
 */

import { useState } from "react";
import { ChevronRight } from "lucide-react";

import { cn } from "@/lib/utils";
import type { AdminActionView } from "@/services/controlPlane/adminActions/adminActionsTypes";

import SidePanel from "../../Console/parts/SidePanel";
import { helpSummary, whyNotText } from "../adminActionsModel";
import { RowActionForm, RowActionModal } from "../RowActionDialog";
import { rowTitle } from "./responseShape";
import { MessageBody, type ResultRow } from "./ResultView";
import { itemRow } from "./resultRows";

export function ResultRowPanel({
  env,
  actions,
  releaseId,
  readBy,
  target,
  onOpenRow,
  onClose,
}: {
  env: { id: string; name: string };
  /** Every action of the environment's running release. */
  actions: readonly AdminActionView[];
  releaseId: string;
  /** The action that answered the row. */
  readBy: string;
  target: ResultRow;
  onOpenRow: (row: ResultRow) => void;
  onClose: () => void;
}) {
  const [acting, setActing] = useState<AdminActionView | null>(null);
  const offered = actions.filter((action) => action.subject === target.subject);
  const title = rowTitle(target.row, target.fields) || `Row ${target.index + 1}`;
  // The release may have changed under the dialog: its form is the running one's.
  const action = acting && (actions.find((candidate) => candidate.procedure === acting.procedure) ?? acting);
  return (
    <>
      <SidePanel title={title} meta={target.trail.join(" › ")} subject={target.at} onClose={onClose} testId="admin-result-row-panel">
        <section className="space-y-2" aria-label="Actions">
          <h3 className="text-meta font-medium text-ink">Actions</h3>
          {offered.length === 0 ? (
            <p className="text-ui text-ink-muted" data-testid="admin-result-row-no-actions">
              No admin action in {env.name}&apos;s running release has the subject <span className="font-mono">{target.subject}</span>.
            </p>
          ) : (
            <ul className="divide-y divide-border-subtle overflow-hidden rounded-lg border border-border">
              {offered.map((candidate) => (
                <li key={candidate.procedure}>
                  <button
                    type="button"
                    onClick={() => setActing(candidate)}
                    className="flex w-full items-center gap-3 px-3 py-2 text-left hover:bg-ink/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
                    data-testid={`admin-result-row-action-${candidate.method}`}
                  >
                    <span className="min-w-0 flex-1">
                      <span className={cn("block text-ui", !candidate.invocable ? "text-ink-muted" : candidate.dangerous ? "text-danger-ink" : "text-ink")}>{candidate.label}</span>
                      <span className="block text-meta text-ink-muted">{candidate.invocable ? helpSummary(candidate.help) : whyNotText(candidate.whyNot, env.name, candidate.roles)}</span>
                    </span>
                    <ChevronRight className="h-4 w-4 shrink-0 text-ink-muted" aria-hidden="true" />
                  </button>
                </li>
              ))}
            </ul>
          )}
          <p className="text-meta text-ink-muted">The fields below are as {readBy} answered them. Run it again to see what an action changed.</p>
        </section>
        <div className="border-t border-border-subtle pt-4">
          <MessageBody context={{ root: target.root, csvName: (list) => `${target.subject}-${list.name}`, rows: { openAt: target.at, onOpen: onOpenRow } }} value={target.row} fields={target.fields} at={`${target.at}.`} trail={[title]} />
        </div>
      </SidePanel>
      {/* Beside the panel, not in it: a key pressed in the dialog is not the panel's. */}
      {action && (
        <RowActionModal env={env} action={action} on={`${target.subject} · ${title}`} onClose={() => setActing(null)}>
          <RowActionForm env={env} action={action} releaseId={releaseId} row={itemRow(action, target.fields, target.row)} />
        </RowActionModal>
      )}
    </>
  );
}
