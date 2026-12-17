// Copyright (c) 2026 Reliant Labs
import { useState } from "react";
import { toast } from "sonner";

import { useGetActivationCarry, useResetActivationCarry } from "@/hooks/trigger-service-hooks_gen";
import { formatAbsoluteTime } from "@/lib/relativeTime";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import ConfirmationDialog from "../../forge-ui/confirmation_dialog";
import Button from "@/components/forge-ui/button";

/**
 * An activation's carry (Workflow.carry): what its last run saved for the
 * next one, read as `previous`. A person can reset it, so the next run
 * starts with no `previous`; the reset is at the revision shown, so a run
 * that saved meanwhile makes it fail rather than be lost. Shown only once
 * something was stored.
 */
export function ActivationCarry({ triggerId }: { triggerId: string }) {
  const query = useGetActivationCarry({ triggerId }, { enabled: !!triggerId });
  const [confirming, setConfirming] = useState(false);
  const reset = useResetActivationCarry({
    onSuccess: () => {
      setConfirming(false);
      toast.success("Carry reset: the next run starts with no previous");
      void query.refetch();
    },
    onError: (error) => {
      setConfirming(false);
      toast.error("Could not reset the carry", { description: error instanceof Error ? error.message : String(error) });
      void query.refetch();
    },
  });
  const carry = query.data?.carry;
  if (!carry || carry.revision === 0n) return null;
  const values = carry.values ?? {};
  const empty = Object.keys(values).length === 0;
  return (
    <section aria-label="Carry" data-testid="activation-carry">
      <div className="mb-1 flex items-center justify-between gap-3">
        <h3 className="text-xs font-semibold text-muted-foreground">Carry</h3>
        {!empty && (
          <Button variant="outline" size="sm" onClick={() => setConfirming(true)} disabled={reset.isPending}>
            Reset
          </Button>
        )}
      </div>
      {empty ? (
        <p className="text-sm text-muted-foreground">
          {carry.resetBy && carry.resetAt
            ? `Reset ${formatAbsoluteTime(timestampDate(carry.resetAt).toISOString())}: the next run starts with no previous.`
            : "Nothing carried."}
        </p>
      ) : (
        <>
          <p className="text-xs text-muted-foreground">
            Saved by run {carry.runId}
            {carry.runStatus ? ` (${carry.runStatus})` : ""}
            {carry.finishedAt ? `, ${formatAbsoluteTime(timestampDate(carry.finishedAt).toISOString())}` : ""} · revision {String(carry.revision)}
            {carry.carryVersion ? ` · carry_version ${carry.carryVersion}` : ""}
          </p>
          <pre className="mt-1 overflow-auto whitespace-pre-wrap break-words rounded border border-border/60 bg-background p-2 text-xs text-foreground">
            {JSON.stringify(values, null, 2)}
          </pre>
        </>
      )}
      <ConfirmationDialog
        open={confirming}
        title="Reset this automation's carry?"
        description="Its next run starts with no previous, as its first run did. What the last run saved is discarded; this cannot be undone."
        confirmLabel="Reset"
        variant="warning"
        loading={reset.isPending}
        onCancel={() => setConfirming(false)}
        onConfirm={() => reset.mutate({ triggerId, expectedRevision: carry.revision })}
      />
    </section>
  );
}
