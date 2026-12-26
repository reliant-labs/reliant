// Copyright (c) 2026 Reliant Labs
import type { RunCarry as RunCarryMessage } from "@/gen/reliant/v1/run_pb";

/** What an outcome of a run's carry save means, in words. */
export function carryOutcomeLabel(outcome: string): string {
  switch (outcome) {
    case "saved":
      return "Saved for the next run";
    case "conflict":
      return "Not saved: another run saved first";
    case "error":
      return "Not saved: the stored carry was kept";
    default:
      return outcome;
  }
}

/**
 * A run's activation carry (Workflow.carry): what it read as `previous` and
 * what it saved for its activation's next run. The values are the ones the
 * workflow's author declared: ids, cursors, counters and decisions.
 */
export function RunCarry({ carry }: { carry: RunCarryMessage }) {
  return (
    <section aria-label="Carry" data-testid="run-carry" className="mt-3 border-t border-border/60 pt-3 text-sm">
      <h4 className="text-xs font-medium text-muted-foreground">Carry</h4>
      <p className={carry.outcome === "saved" ? "mt-1 text-foreground" : "mt-1 text-warning-ink"}>
        {carryOutcomeLabel(carry.outcome)}
        {carry.outcome === "saved" ? ` (revision ${String(carry.revisionOut)})` : ""}
      </p>
      {carry.note && <p className="mt-1 text-xs text-muted-foreground">{carry.note}</p>}
      <div className="mt-2 grid gap-2 sm:grid-cols-2">
        <CarryValues label={`Read (revision ${String(carry.revisionIn)})`} values={carry.carryIn} empty="Nothing: the activation's first run, or after a reset" />
        <CarryValues label="Saved" values={carry.carryOut} empty="Nothing saved" />
      </div>
    </section>
  );
}

function CarryValues({ label, values, empty }: { label: string; values?: Record<string, unknown>; empty: string }) {
  return (
    <div>
      <h5 className="text-xs text-muted-foreground">{label}</h5>
      {values && Object.keys(values).length > 0 ? (
        <pre className="mt-1 overflow-auto whitespace-pre-wrap break-words rounded border border-border/60 bg-background p-2 text-xs text-foreground">
          {JSON.stringify(values, null, 2)}
        </pre>
      ) : (
        <p className="mt-1 text-xs text-muted-foreground">{empty}</p>
      )}
    </div>
  );
}
