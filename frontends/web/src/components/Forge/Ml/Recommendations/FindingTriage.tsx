// Copyright (c) 2026 Reliant Labs

/**
 * A finding's triage in the side panel (02-views §9): Assign, Snooze,
 * Resolve and Reopen, each as a small form that asks for the reason the rpc
 * requires (Assign also for a member of the org, Snooze for how long), and
 * the finding's history (ListMlFindingHistory: who did what, why, when).
 *
 * Triage needs the stored answer: when ListMlFindings says stored=false the
 * evaluator has not recorded this org yet, so the buttons stay disabled and
 * say so. In a read-only scope (the demo) they are disabled with its reason.
 */

import { useState } from "react";

import Button from "@/components/forge-ui/button";
import { MlFindingState, type MlFinding } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { useCurrentIssueUser, useOrgMembers } from "@/hooks/observability-queries";

import { CONTROL_FIELD } from "../../controlStyles";
import { useObsReadOnly } from "../../Observability/obsReadOnly";
import { useMlGate } from "../MlParts";
import { EmptyNote, findingStateOf, fmtAgo, fmtTime, tsMs, useMl } from "../kit";
import { eventKindLabel, SNOOZE_CHOICES, triageActions, type TriageAction } from "./recsModel";
import { useTriage } from "./useTriage";

export const NOT_STORED = "Triage opens once the findings evaluator has recorded this organization.";

/**
 * A user id as a name, from the org's roster and the caller: assignees and
 * resolvers are user ids on the wire. Unknown ids (and "system") read as given.
 */
export function usePersonName(): (id: string) => string {
  const { orgId } = useMlGate();
  const me = useCurrentIssueUser().data ?? null;
  const members = useOrgMembers(orgId);
  const names = new Map((members.data?.users ?? []).map((u) => [u.id, u.name] as const));
  if (me) names.set(me.id, me.name);
  return (id) => names.get(id) ?? id;
}

const ACTION_LABELS: Record<TriageAction, string> = { assign: "Assign", snooze: "Snooze", resolve: "Resolve", reopen: "Reopen" };
const FIELD = `${CONTROL_FIELD} h-8 px-2 text-ui`;
const DAY_MS = 86_400_000;

export function FindingTriage({ finding: f, stored }: { finding: MlFinding; stored: boolean }) {
  const { readOnly, reason: readOnlyReason } = useObsReadOnly();
  const disabledWhy = readOnly ? (readOnlyReason ?? "Read-only") : !stored ? NOT_STORED : undefined;
  const [open, setOpen] = useState<TriageAction | null>(null);
  return (
    <div className="space-y-2" data-testid="ml-finding-triage">
      <div className="flex flex-wrap items-center gap-2">
        {triageActions(f).map((a) => (
          <Button key={a} variant={open === a ? "primary" : "outline"} size="sm" disabled={!!disabledWhy} title={disabledWhy} onClick={() => setOpen(open === a ? null : a)} data-testid={`ml-triage-${a}`}>
            {ACTION_LABELS[a]}
          </Button>
        ))}
      </div>
      {open && !disabledWhy && <TriageForm key={open} action={open} finding={f} onDone={() => setOpen(null)} />}
    </div>
  );
}

function TriageForm({ action, finding: f, onDone }: { action: TriageAction; finding: MlFinding; onDone: () => void }) {
  const triage = useTriage();
  const { orgId } = useMlGate();
  const me = useCurrentIssueUser().data ?? null;
  const members = useOrgMembers(orgId);
  const [reason, setReason] = useState("");
  const [assignee, setAssignee] = useState(f.assignee);
  const [days, setDays] = useState<number>(SNOOZE_CHOICES[0].days);
  const people = [...(members.data?.users ?? [])];
  if (me && !people.some((p) => p.id === me.id)) people.push(me);
  if (f.assignee && !people.some((p) => p.id === f.assignee)) people.push({ id: f.assignee, name: f.assignee });
  people.sort((a, b) => a.name.localeCompare(b.name));

  const submit = () => {
    const base = { findingId: f.id, reason: reason.trim() };
    const req =
      action === "assign" ? { ...base, action, assignee } : action === "snooze" ? { ...base, action, untilMs: Date.now() + days * DAY_MS } : { ...base, action };
    triage.mutate(req, { onSuccess: onDone });
  };
  return (
    <form
      className="space-y-2 rounded-md border border-border bg-surface-sunken p-3"
      onSubmit={(e) => {
        e.preventDefault();
        if (reason.trim()) submit();
      }}
      data-testid={`ml-triage-form-${action}`}
    >
      {action === "assign" && (
        <label className="flex items-center gap-2 text-meta text-ink-muted">
          Assignee
          <select value={assignee} onChange={(e) => setAssignee(e.target.value)} className={FIELD} data-testid="ml-triage-assignee">
            <option value="">Unassigned</option>
            {people.map((p) => (
              <option key={p.id} value={p.id}>
                {p.id === me?.id ? `${p.name} (you)` : p.name}
              </option>
            ))}
          </select>
        </label>
      )}
      {action === "snooze" && (
        <label className="flex items-center gap-2 text-meta text-ink-muted">
          Snooze for
          <select value={days} onChange={(e) => setDays(Number(e.target.value))} className={FIELD} data-testid="ml-triage-until">
            {SNOOZE_CHOICES.map((c) => (
              <option key={c.days} value={c.days}>
                {c.label}
              </option>
            ))}
          </select>
        </label>
      )}
      <label className="block space-y-1 text-meta text-ink-muted">
        <span>Reason</span>
        <textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} maxLength={2000} required className={`${CONTROL_FIELD} block w-full px-2 py-1 text-ui`} data-testid="ml-triage-reason" />
      </label>
      {triage.error && (
        <p className="text-meta text-danger-ink" role="alert">
          {triage.error.message}
        </p>
      )}
      <div className="flex items-center gap-2">
        <Button type="submit" size="sm" variant="primary" disabled={!reason.trim() || triage.isPending} loading={triage.isPending} data-testid="ml-triage-submit">
          {ACTION_LABELS[action]}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onDone}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

/** The finding's history, newest first; only a stored answer has one. */
export function FindingHistory({ finding: f, stored }: { finding: MlFinding; stored: boolean }) {
  const q = useMl("listMlFindingHistory", { findingId: f.id }, { enabled: stored });
  const name = usePersonName();
  if (!stored) return <EmptyNote>No history: the findings evaluator has not recorded this organization yet.</EmptyNote>;
  if (q.isLoading) return <p className="text-meta text-ink-muted">Loading history…</p>;
  const events = q.data?.kind === "ok" ? q.data.data.events : [];
  if (events.length === 0) return <EmptyNote>No history yet.</EmptyNote>;
  const nowMs = Date.now();
  return (
    <ol className="space-y-1.5 text-ui" data-testid="ml-finding-history">
      {events.map((e) => (
        <li key={e.id} className="flex items-baseline gap-2" data-testid={`ml-history-${e.id}`}>
          <span className="w-24 shrink-0 text-meta tabular-nums text-ink-muted" title={fmtTime(tsMs(e.occurredAt))}>
            {fmtAgo(tsMs(e.occurredAt), nowMs)}
          </span>
          <span className="min-w-0 flex-1">
            <span className="font-medium text-ink">{eventKindLabel(e.kind)}</span>
            {e.assignee && <span className="text-ink-muted"> → {name(e.assignee)}</span>}
            {e.snoozedUntil && <span className="text-ink-muted"> until {fmtTime(tsMs(e.snoozedUntil))}</span>}
            {e.toState !== MlFindingState.UNSPECIFIED && e.fromState !== e.toState && <span className="text-ink-muted"> · {findingStateOf(e.toState).label}</span>}
            <span className="text-ink-muted"> · {e.actorName || e.actorId || "system"}</span>
            {e.reason && <span className="block text-meta text-ink-muted">{e.reason}</span>}
          </span>
        </li>
      ))}
    </ol>
  );
}
