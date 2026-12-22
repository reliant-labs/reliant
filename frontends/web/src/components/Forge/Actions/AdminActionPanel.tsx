// Copyright (c) 2026 Reliant Labs

/**
 * One admin action's page: its help, what running it asks for, the form drawn from
 * its request's JSON Schema, the confirmation, and what the run came to,
 * then this action's recent runs.
 *
 * The flow, in order:
 *   1. the form, checked field by field (adminActionForm.ts) — the server
 *      checks again, this only puts the problem beside its field;
 *   2. the confirmation (AdminActionConfirmDialog): the reason and the typed
 *      environment name the server will require;
 *   3. InvokeAdminAction with the release the form was built from and one
 *      idempotency key per attempt (a retry of a dropped attempt answers the
 *      same run instead of running twice);
 *   4. the result (AdminRunResult): the run's status and, when it succeeded
 *      now, the redacted response, with Load more for a read that pages and
 *      a side panel for a row that has actions (result/ResultRowPanel.tsx).
 *
 * Free of routing: the page passes the environment, the procedure and the
 * hrefs (AdminActionsPages.tsx), the tests a fake AdminActionsService.
 */

import { useState } from "react";
import { SearchX } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useAdminActionsListing } from "@/hooks/admin-action-queries";

import { StateFrame } from "../Observability/ObsStates";
import { type AdminActionHrefs } from "./AdminActionBits";
import type { AdminEnv } from "./AdminActionsList";
import { AdminActionForm, outcomeIsStale, type AdminActionOutcome } from "./AdminActionRunForm";
import { AdminActionsError, AdminActionsOff } from "./AdminActionsStates";
import { ResultRowPanel } from "./result/ResultRowPanel";
import type { ResultRow } from "./result/ResultView";

export function AdminActionPanel({ env, procedure, hrefs }: { env: AdminEnv; procedure: string; hrefs: AdminActionHrefs }) {
  const listing = useAdminActionsListing(env.id);
  // The outcome of the last attempt outlives the form: a refusal that says the
  // release changed re-reads the actions, which draws a new form.
  const [outcome, setOutcome] = useState<AdminActionOutcome>(null);
  // So does the result's open row: an action run from it may be what learns of the new release.
  const [openRow, setOpenRow] = useState<ResultRow | null>(null);
  if (listing.isPending) {
    return (
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  }
  if (listing.isError) {
    return <AdminActionsError error={listing.error} subject="admin actions" onRetry={() => void listing.refetch()} retrying={listing.isFetching} />;
  }
  if (!listing.data.enabled) return <AdminActionsOff env={env.name} />;
  const action = listing.data.actions.find((candidate) => candidate.procedure === procedure);
  if (!action) {
    return (
      <StateFrame
        icon={<SearchX className="h-4 w-4" />}
        title={`${env.name}'s running release has no action ${procedure}`}
        testId="admin-action-not-found"
        actions={
          <Button variant="outline" size="sm" href={hrefs.list()} data-testid="admin-action-not-found-back">
            All admin actions
          </Button>
        }
      >
        <p>It may have been removed or renamed in a later release, or it belongs to another environment&apos;s release.</p>
      </StateFrame>
    );
  }
  return (
    <>
      <AdminActionForm
        // A new release (or a changed schema) is a new form: nothing typed for the old one is sent to the new one.
        key={`${listing.data.releaseId}/${action.schemaDigest}`}
        env={env}
        action={action}
        releaseId={listing.data.releaseId}
        hrefs={hrefs}
        outcome={outcome}
        onOutcome={(next) => {
          setOutcome(next);
          // Another page of the same result keeps its rows; anything else is another answer.
          if (!(next?.kind === "result" && outcome?.kind === "result" && next.result === outcome.result)) setOpenRow(null);
          if (outcomeIsStale(next)) void listing.refetch();
        }}
        rows={{ openAt: openRow?.at ?? null, onOpen: setOpenRow }}
      />
      {openRow && (
        <ResultRowPanel env={env} actions={listing.data.actions} releaseId={listing.data.releaseId} readBy={action.label} target={openRow} onOpenRow={setOpenRow} onClose={() => setOpenRow(null)} />
      )}
    </>
  );
}
