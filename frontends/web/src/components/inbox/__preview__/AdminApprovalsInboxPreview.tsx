// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY proving harness for admin action approvals in the Inbox. NOT a
 * product surface.
 *
 * The real Inbox rows (InboxItem → AdminActionApprovalInbox → the decision
 * card), over the shop fixture pack plus an AdminActionsService overlay that
 * answers the run and batch reads and the decision, so the cards can be
 * looked at in every colour scheme and screenshotted. Mock data only.
 *
 *   /inbox-admin-approvals-preview              light
 *   …?dark=1&scheme=pure-black                  dark
 */

import { useEffect, useMemo } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { create } from "@bufbuild/protobuf";

import { AdminActionRunStatus, AdminActionsService } from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { InboxCategory, InboxItemKind, InboxItemSchema, type InboxItem as InboxItemData } from "@/gen/reliant/v1/inbox_pb";
import { answering } from "@/fixtures/overlay";
import { FixturePreview } from "@/fixtures/preview";
import { SHOP_SERVE, shopPack } from "@/fixtures/shop";

import { InboxItem } from "../InboxItem";

const SHOP = shopPack();
const CONTROL = "rounded-md border border-border bg-background px-2 py-1 text-sm text-foreground";
const SCHEMES = ["reliant", "professional-blue", "refined-neutral", "modern-teal", "slate", "purple-classic", "pure-black"] as const;

const ts = (ms: number) => ({ seconds: BigInt(Math.floor(ms / 1000)), nanos: 0 });
const iso = (ms: number) => new Date(ms).toISOString();

const REFUND = "/orders.v1.OrderService/RefundOrder";
const DELETE = "/users.v1.UserService/DeleteUser";

/** The runs the control plane holds, as of `now`. */
function runs(now: number) {
  const base = { environmentId: "env-prod", releaseId: "rel-42", workload: "api", via: "console", status: AdminActionRunStatus.PENDING_APPROVAL };
  const refund = (id: string, extra: Record<string, unknown> = {}) => ({
    ...base,
    id,
    procedure: REFUND,
    label: "Refund order",
    batchId: "batch-inc-231",
    actor: { kind: "user", id: "u-ana", name: "ana@acme.test" },
    reason: "Refunds for the outage's double charges (INC-231)",
    approval: { id: "ap-batch", required: 2, status: "pending", expiresAt: ts(now + 3 * 3600_000), decisions: [{ userId: "u-sam", email: "sam@acme.test", decision: 1, reason: "Matches the incident list", decidedAt: ts(now - 20 * 60_000) }] },
    createdAt: ts(now - 40 * 60_000),
    ...extra,
  });
  return [
    refund("run-r1"),
    refund("run-r2"),
    refund("run-r3", { status: AdminActionRunStatus.SUCCEEDED, approval: undefined }),
    {
      ...base,
      id: "run-d1",
      procedure: DELETE,
      label: "Delete user",
      batchId: "",
      actor: { kind: "user", id: "u-lee", name: "lee@acme.test" },
      reason: "GDPR erasure request #8812, verified by support",
      approval: { id: "ap-delete", required: 1, status: "pending", expiresAt: ts(now + 22 * 3600_000), decisions: [] },
      createdAt: ts(now - 2 * 3600_000),
    },
  ];
}

function overlay(now: number) {
  const m = AdminActionsService.method;
  return answering("inbox-admin-approvals", [m.getAdminActionRun, m.listAdminActionRuns, m.decideAdminActionRun], (method, request) => {
    const all = runs(now);
    if (method === m.getAdminActionRun) return { run: all.find((run) => run.id === (request as { runId: string }).runId) };
    if (method === m.listAdminActionRuns) return { runs: all.filter((run) => run.batchId && run.batchId === (request as { batchId?: string }).batchId), nextCursor: "" };
    const run = all.find((r) => r.id === (request as { runId: string }).runId)!;
    return { run: { ...run, status: AdminActionRunStatus.RUNNING } };
  });
}

function items(now: number): InboxItemData[] {
  const common = { kind: InboxItemKind.ADMIN_ACTION_APPROVAL, category: InboxCategory.NEEDS_YOU };
  const approval = (value: Record<string, unknown>) => ({ case: "adminActionApproval" as const, value: { orgId: "org-acme", environmentId: "env-prod", environmentName: "prod", via: "console", requesterKind: "user", ...value } });
  return [
    create(InboxItemSchema, {
      ...common,
      itemId: "admin_action_approval:org-acme:ap-batch",
      waitingSince: iso(now - 40 * 60_000),
      payload: approval({
        approvalId: "ap-batch",
        runId: "run-r1",
        procedure: REFUND,
        label: "Refund order",
        requesterId: "u-ana",
        requesterName: "ana@acme.test",
        reasonPresent: true,
        approvalsReceived: 1,
        approvalsRequired: 2,
        expiresAt: iso(now + 3 * 3600_000),
        batchId: "batch-inc-231",
        runCount: 2,
      }),
    }),
    create(InboxItemSchema, {
      ...common,
      itemId: "admin_action_approval:org-acme:ap-delete",
      waitingSince: iso(now - 2 * 3600_000),
      payload: approval({
        approvalId: "ap-delete",
        runId: "run-d1",
        procedure: DELETE,
        label: "Delete user",
        requesterId: "u-lee",
        requesterName: "lee@acme.test",
        reasonPresent: true,
        approvalsReceived: 0,
        approvalsRequired: 1,
        expiresAt: iso(now + 22 * 3600_000),
        runCount: 1,
      }),
    }),
  ];
}

type PreviewSearch = { dark?: string; scheme?: string };

export default function AdminApprovalsInboxPreview() {
  const search = useSearch({ strict: false }) as PreviewSearch;
  const navigate = useNavigate();
  const dark = !!search.dark && search.dark !== "0";
  const scheme = search.scheme ?? "reliant";
  // One clock read per mount: the fixtures are relative to it.
  const now = useMemo(() => Date.now(), []);
  const fixtures = useMemo(() => overlay(now), [now]);
  const rows = useMemo(() => items(now), [now]);

  useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
    document.documentElement.setAttribute("data-color-scheme", scheme);
  }, [dark, scheme]);

  const go = (next: Record<string, unknown>) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, ...next }), replace: true } as never);

  return (
    <FixturePreview pack={SHOP} overlay={fixtures} serve={SHOP_SERVE}>
      <div className="min-h-screen bg-background p-6 text-foreground">
        <div className="mb-4 flex flex-wrap items-center gap-3" data-testid="preview-controls">
          <select value={scheme} onChange={(e) => go({ scheme: e.target.value })} className={CONTROL}>
            {SCHEMES.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
          <button type="button" onClick={() => go({ dark: dark ? undefined : "1" })} className={CONTROL}>
            {dark ? "Dark" : "Light"}
          </button>
        </div>
        <div className="mx-auto max-w-3xl">
          <h1 className="mb-3 text-title">Inbox</h1>
          <h2 className="mb-2 text-section">Admin action approvals</h2>
          <ul className="divide-y divide-border-subtle" data-testid="inbox-admin-approvals-preview">
            {rows.map((item) => (
              <InboxItem key={item.itemId} item={item} showProject={false} onDismiss={() => {}} />
            ))}
          </ul>
        </div>
      </div>
    </FixturePreview>
  );
}
