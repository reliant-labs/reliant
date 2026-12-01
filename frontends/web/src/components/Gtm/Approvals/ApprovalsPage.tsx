// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Settings › Approvals (/gtm/settings/approvals): the org's auto-approve rules (GetApprovalSettings), the
 * kill switch that pauses them all (SetAutoRulesPaused), the suppression
 * list no auto-send reaches (ListSuppressions), and what the rules did in
 * the last 7 days (ListAutoActions), each linking to its item and naming
 * the rule and the person who set it: the approver of record.
 *
 * Every rule is a person's, set here: no agent can create, change or turn
 * one on. A rule covers items only, never a fact or a strategy. The server
 * checks every guardrail again at the moment a rule acts; what this page
 * disables is a courtesy.
 */

import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Pencil, Plus, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";

import Button from "@/components/forge-ui/button";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import EmptyState from "@/components/forge-ui/empty_state";
import Input from "@/components/forge-ui/input";
import PageHeader from "@/components/forge-ui/page_header";
import Tag from "@/components/forge-ui/tag";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { GtmAutoActionOutcome, GtmAutoRuleKind, type GtmAutoAction, type GtmAutoRule } from "@/gen/reliant/v1/gtm_pb";
import {
  useAddSuppression,
  useDeleteAutoRule,
  useGetApprovalSettings,
  useGetItem,
  useListAutoActions,
  useListCampaigns,
  useListSuppressions,
  useRemoveSuppression,
  useSetAutoRulesPaused,
  useSetAutoSendCaps,
} from "@/hooks/gtm-service-hooks_gen";

import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { ItemDialog } from "../shared/ItemDialog";
import { formatLabel } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";
import { AutoRuleForm, RULE_KIND_LABEL } from "./AutoRuleForm";
import { usePersonNames } from "./usePersonNames";

type RuleRow = GtmAutoRule & Record<string, unknown>;
type ActionRow = GtmAutoAction & Record<string, unknown>;

/** The audit window the page shows, in days. */
export const AUDIT_DAYS = 7;

const OUTCOME_LABEL: Record<number, string> = {
  [GtmAutoActionOutcome.APPROVED]: "Approved",
  [GtmAutoActionOutcome.PENDING]: "Sending",
  [GtmAutoActionOutcome.SENT]: "Sent",
  [GtmAutoActionOutcome.NOT_SENT]: "Not sent",
  [GtmAutoActionOutcome.IN_DOUBT]: "Send in doubt",
};

export function ApprovalsPage() {
  return (
    <GtmShell page="settings">
      <ApprovalsView />
    </GtmShell>
  );
}

export function ApprovalsView() {
  const orgId = useGtmOrgId();
  const settingsQ = useGetApprovalSettings({ orgId }, { enabled: !!orgId });
  const campaignsQ = useListCampaigns({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const personName = usePersonNames(orgId);
  // undefined: closed; null: a new rule; an id: editing that rule, read live
  // from the list so that after a conflict it is on the current revision.
  const [editing, setEditing] = useState<string | null | undefined>(undefined);
  const [deleting, setDeleting] = useState<GtmAutoRule | null>(null);
  const onError = useGtmWriteError();
  const pause = useSetAutoRulesPaused({ onError });
  const del = useDeleteAutoRule({ onError, onSuccess: () => setDeleting(null) });

  const rules = useMemo(() => (settingsQ.data?.rules ?? []) as RuleRow[], [settingsQ.data]);
  const editingRule = typeof editing === "string" ? rules.find((r) => r.id === editing) : undefined;
  const campaignName = useMemo(() => new Map((campaignsQ.data?.campaigns ?? []).map((c) => [c.id, c.name])), [campaignsQ.data]);
  const paused = settingsQ.data?.paused ?? false;

  const columns: DataTableColumn<RuleRow>[] = [
    {
      key: "name",
      header: "Rule",
      stackTitle: true,
      render: (_, r) => (
        <span className="flex min-w-0 flex-col gap-0.5">
          <span className="truncate font-medium text-ink">{r.name}</span>
          <span className="text-xs text-ink-muted">{RULE_KIND_LABEL[r.kind] ?? "Unknown"}</span>
          {/* Only while it is off: a server that predates the reason turns a rule on without clearing it. */}
          {!r.enabled && r.pausedReason && (
            <span className="whitespace-normal text-xs text-warning-ink" data-testid="gtm-rule-paused-reason">
              Paused by the system{r.pausedAt ? ` on ${timestampDate(r.pausedAt).toLocaleDateString()}` : ""}: {r.pausedReason}. Turn it back on once the
              alias sends in Gmail.
            </span>
          )}
        </span>
      ),
    },
    { key: "enabled", header: "State", width: "80px", render: (_, r) => <Tag>{r.enabled ? "On" : "Off"}</Tag> },
    {
      key: "scope",
      header: "Covers",
      render: (_, r) => (
        <span className="block whitespace-normal text-ink-muted">
          {r.formats.map(formatLabel).join(", ")} · {r.allCampaigns ? "every campaign" : r.campaignIds.map((id) => campaignName.get(id) ?? "a deleted campaign").join(", ")}
        </span>
      ),
    },
    {
      key: "email",
      header: "Recipients, caps and account",
      render: (_, r) =>
        r.kind === GtmAutoRuleKind.EMAIL_SEND ? (
          <span className="block whitespace-normal text-ink-muted">
            {r.allowAnyRecipient ? "anyone" : [...r.allowedDomains.map((d) => `@${d}`), ...r.allowedAddresses].join(", ")} · {ruleLimits(r)}from{" "}
            {r.fromAddress ? `${r.fromAddress} via ${r.senderAddress}` : r.senderAddress}
          </span>
        ) : (
          <span className="text-ink-muted">—</span>
        ),
    },
    {
      key: "sendFromReview",
      header: "Send drafts without item review",
      width: "130px",
      // The table's headers do not wrap (whitespace-nowrap); this long one must, or it runs into "Last set by".
      headerClassName: "whitespace-normal! py-1.5 leading-tight",
      render: (_, r) => (r.kind === GtmAutoRuleKind.EMAIL_SEND ? <Tag tone={r.sendFromReview ? "warning" : "neutral"}>{r.sendFromReview ? "On" : "Off"}</Tag> : <span className="text-ink-muted">—</span>),
    },
    {
      key: "updatedBy",
      header: "Last set by",
      width: "150px",
      render: (_, r) => (
        <span className="block truncate text-ink-muted" title={`Created by ${personName(r.createdBy)}`}>
          {personName(r.updatedBy)} · rev {r.revision}
        </span>
      ),
    },
    {
      key: "actions",
      header: "Actions",
      srHeader: true,
      interactive: true,
      width: "150px",
      render: (_, r) => (
        <span className="flex gap-1">
          <Button variant="ghost" size="xs" leftIcon={<Pencil />} onClick={() => setEditing(r.id)} aria-haspopup="dialog" aria-label={`Edit ${r.name}`}>
            Edit
          </Button>
          <Button variant="ghost" size="xs" leftIcon={<Trash2 />} onClick={() => setDeleting(r)} aria-haspopup="dialog" aria-label={`Delete ${r.name}`}>
            Delete
          </Button>
        </span>
      ),
    },
  ];

  return (
    <>
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
        <PageHeader
          title="Approvals"
          meta={<span>Rules that approve items or send emails without asking you each time. Only a person sets them; they never cover facts or strategies.</span>}
          className=""
        />
        <Button variant="primary" size="sm" leftIcon={<Plus />} onClick={() => setEditing(null)} aria-haspopup="dialog">
          New rule
        </Button>
      </div>

      {settingsQ.isError ? (
        <EmptyState title="Couldn't load approvals" description="Something went wrong reading this org's rules." actionLabel="Try again" onAction={() => void settingsQ.refetch()} />
      ) : (
        <>
          <section className="rounded-lg border border-border p-4" data-testid="gtm-approvals-kill-switch">
            <ToggleSwitch
              checked={paused}
              disabled={settingsQ.isPending || pause.isPending}
              onChange={(next) => pause.mutate({ orgId, paused: next })}
              label="Pause every auto-approve rule"
              description={
                paused
                  ? "Paused: nothing is approved or sent without a person, whatever the rules say. A send already evaluated is stopped at the moment it would go out."
                  : "Rules that are on act now. Pausing stops them all at once."
              }
            />
            <p className="mt-2 text-xs text-ink-muted">A send already claimed may still go out.</p>
          </section>

          {settingsQ.data && (
            <OrgCaps key={`${settingsQ.data.hourlyCap}/${settingsQ.data.dailyCap}`} hourly={settingsQ.data.hourlyCap} daily={settingsQ.data.dailyCap} />
          )}

          <section aria-labelledby="gtm-rules" className="space-y-3" data-testid="gtm-approvals-rules">
            <h2 id="gtm-rules" className="text-base font-semibold text-ink">
              Rules
            </h2>
            <DataTable
              columns={columns}
              data={rules}
              loading={settingsQ.isPending}
              getRowKey={(r) => r.id}
              layout="fixed"
              stacked
              ariaLabel="Auto-approve rules"
              emptyMessage="No rules: every email needs your approval card, and every item your approval."
            />
          </section>

          <Suppressions />
          <RecentActions personName={personName} />
        </>
      )}

      {editing === null && <AutoRuleForm key="new" onClose={() => setEditing(undefined)} />}
      {editingRule && <AutoRuleForm key={`${editingRule.id}@${editingRule.revision}`} rule={editingRule} onClose={() => setEditing(undefined)} />}
      <ConfirmationDialog
        open={!!deleting}
        title={`Delete ${deleting?.name ?? "this rule"}?`}
        description="It stops acting at once. What it already approved or sent stays in the record below."
        confirmLabel="Delete rule"
        variant="danger"
        loading={del.isPending}
        onCancel={() => setDeleting(null)}
        onConfirm={() => deleting && del.mutate({ orgId, id: deleting.id })}
      />
    </>
  );
}

/** A rule's own lower limits, when it set any: "2/hour, 10/day · ". */
function ruleLimits(r: GtmAutoRule): string {
  const parts = [r.hourlyCap ? `${r.hourlyCap}/hour` : "", r.dailyCap ? `${r.dailyCap}/day` : ""].filter(Boolean);
  return parts.length ? `at most ${parts.join(", ")} · ` : "";
}

/** The org's auto-send caps: per rolling hour and day, counted across every rule. */
function OrgCaps({ hourly, daily }: { hourly: number; daily: number }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const [h, setH] = useState(String(hourly));
  const [d, setD] = useState(String(daily));
  const save = useSetAutoSendCaps({ onError });
  const hn = Number(h);
  const dn = Number(d);
  const valid = Number.isInteger(hn) && Number.isInteger(dn) && hn >= 1 && hn <= 1000 && dn >= 1 && dn <= 10000 && hn <= dn;
  const changed = hn !== hourly || dn !== daily;
  return (
    <section aria-labelledby="gtm-caps" className="space-y-3 rounded-lg border border-border p-4" data-testid="gtm-approvals-caps">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 id="gtm-caps" className="text-base font-semibold text-ink">
          Auto-send caps
        </h2>
        <span className="text-sm text-ink-muted">At most this many emails go out without a card, across every rule.</span>
      </div>
      <form
        className="flex flex-wrap items-end gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (valid && changed) save.mutate({ orgId, hourlyCap: hn, dailyCap: dn });
        }}
      >
        <label className="block space-y-1.5 text-sm">
          <span className="font-medium text-ink">Per hour</span>
          <Input type="number" min={1} max={1000} value={h} onChange={(e) => setH(e.target.value)} className="w-28" />
        </label>
        <label className="block space-y-1.5 text-sm">
          <span className="font-medium text-ink">Per day</span>
          <Input type="number" min={1} max={10000} value={d} onChange={(e) => setD(e.target.value)} className="w-28" />
        </label>
        <Button type="submit" variant="secondary" size="sm" disabled={!valid || !changed} loading={save.isPending}>
          Save caps
        </Button>
        {!valid && <span className="text-xs text-ink-muted">Per hour from 1 to 1000, per day from 1 to 10000, and per hour at most per day.</span>}
      </form>
    </section>
  );
}

/** The suppression list: addresses and bare domains no send reaches. */
function Suppressions() {
  const orgId = useGtmOrgId();
  const listQ = useListSuppressions({ orgId }, { enabled: !!orgId });
  const onError = useGtmWriteError();
  const [entry, setEntry] = useState("");
  const add = useAddSuppression({ onError, onSuccess: () => setEntry("") });
  const remove = useRemoveSuppression({ onError });
  const value = entry.trim().toLowerCase();
  const entries = listQ.data?.suppressions ?? [];

  return (
    <section aria-labelledby="gtm-suppressions" className="space-y-3" data-testid="gtm-approvals-suppressions">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 id="gtm-suppressions" className="text-base font-semibold text-ink">
          Suppression list
        </h2>
        <span className="text-sm text-ink-muted">
          People who opted out. No email goes to them, with a card or without, until a person removes the entry. A domain covers its subdomains; an
          address covers its +tag variants.
        </span>
      </div>
      <form
        className="flex max-w-md gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          if (value) add.mutate({ orgId, entry: value });
        }}
      >
        <Input value={entry} onChange={(e) => setEntry(e.target.value)} placeholder="ann@example.com or example.com" aria-label="Address or domain to suppress" />
        <Button type="submit" variant="secondary" size="sm" disabled={!value} loading={add.isPending}>
          Add
        </Button>
      </form>
      {entries.length === 0 ? (
        <p className="text-sm text-ink-muted">{listQ.isPending ? "Loading…" : "No one is suppressed."}</p>
      ) : (
        <ul className="divide-y divide-border rounded-lg border border-border" aria-label="Suppressed addresses and domains">
          {entries.map((s) => (
            <li key={s.entry} className="flex items-center justify-between gap-2 px-3 py-1.5 text-sm">
              <span className="font-mono text-ink">{s.entry}</span>
              <Button variant="ghost" size="xs" onClick={() => remove.mutate({ orgId, entry: s.entry })} aria-label={`Remove ${s.entry}`}>
                Remove
              </Button>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

/** What the rules approved or sent in the last AUDIT_DAYS days, newest first, each opening its item. */
function RecentActions({ personName }: { personName: (userId: string) => string }) {
  const orgId = useGtmOrgId();
  const actionsQ = useListAutoActions({ orgId, days: AUDIT_DAYS }, { enabled: !!orgId });
  const [openId, setOpenId] = useState<string | null>(null);
  const itemQ = useGetItem({ orgId, id: openId ?? "" }, { enabled: !!orgId && !!openId });
  const actions = (actionsQ.data?.actions ?? []) as ActionRow[];

  const columns: DataTableColumn<ActionRow>[] = [
    {
      key: "item",
      header: "Item",
      stackTitle: true,
      interactive: true,
      render: (_, a) => (
        <Button variant="ghost" size="xs" onClick={() => setOpenId(a.itemId)} aria-haspopup="dialog" aria-label={`Open item ${a.itemId}`}>
          <span className="font-mono">{a.itemId}</span>
        </Button>
      ),
    },
    {
      key: "text",
      header: "Approved by",
      render: (_, a) => (
        <span className="block whitespace-normal text-ink">
          auto-approved under {a.ruleName} (rev {a.ruleRevision}) set by {personName(a.approver)}
          {a.sendFromReview && <span className="text-ink-muted"> (sent from review)</span>}
          {a.fromAddress && <span className="text-ink-muted"> (as {a.fromAddress})</span>}
        </span>
      ),
    },
    { key: "outcome", header: "Outcome", width: "120px", render: (_, a) => <Tag tone={a.outcome === GtmAutoActionOutcome.IN_DOUBT ? "warning" : "neutral"}>{OUTCOME_LABEL[a.outcome] ?? "Unknown"}</Tag> },
    {
      key: "createdAt",
      header: "When",
      width: "170px",
      render: (_, a) => <span className="text-ink-muted">{a.createdAt ? timestampDate(a.createdAt).toLocaleString() : ""}</span>,
    },
  ];

  return (
    <section aria-labelledby="gtm-auto-actions" className="space-y-3" data-testid="gtm-approvals-actions">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 id="gtm-auto-actions" className="text-base font-semibold text-ink">
          Auto-approved in the last {AUDIT_DAYS} days
        </h2>
        {actionsQ.data?.truncated && <span className="text-sm text-ink-muted">Showing the newest {actions.length}.</span>}
      </div>
      <DataTable
        columns={columns}
        data={actions}
        loading={actionsQ.isPending}
        getRowKey={(a) => a.id}
        layout="fixed"
        stacked
        ariaLabel="Auto-approvals"
        emptyMessage="Nothing was approved or sent by a rule."
      />
      <ItemDialog item={openId ? (itemQ.data?.item ?? null) : null} onClose={() => setOpenId(null)} />
    </section>
  );
}
