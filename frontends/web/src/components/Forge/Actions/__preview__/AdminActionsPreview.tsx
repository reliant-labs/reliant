// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY proving harness for Admin actions. NOT a product surface.
 *
 * The real views (the list, an action's form and confirmation, the runs),
 * inside the app's shell and the console's bar (ConsolePreviewFrame), on
 * their real client over the shop fixture pack plus an AdminActionsService
 * overlay — unauthenticated, no backend — so every state can be looked at in
 * every colour scheme and screenshotted. The control plane does not serve
 * AdminActionsService yet; this is the only place its answers exist.
 *
 *   /forge-admin-actions-preview                      the list
 *   …?view=runs                                       the runs, one waiting for approval
 *   (the list)                                        also the runs waiting for approval, a batch among them
 *   …?view=bulk                                       Refund order over staging's orders (BulkActionDialog)
 *   …?action=/orders.v1.OrderService/RefundOrder       one action's form (Run it: the fake answers)
 *   …?action=/customers.v1.CustomerAdminService/FindCustomers    a paged read: Run it for its table, then Load more
 *                                      …/LookUpCustomer|ListVouchers|IssueVoucher   sections, a wide table, a date to pick
 *                                      (LookUpCustomer's devices open a side panel with their actions)
 *   …&case=off|not-served|none|keys|blocked           the states
 *   …&dark=1&scheme=pure-black
 */

import { useEffect, useMemo } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";

import PageHeader from "@/components/forge-ui/page_header";
import Tabs from "@/components/forge-ui/tabs";
import {
  AdminActionConfirm,
  AdminActionReason,
  AdminActionRunStatus,
  AdminActionSchema,
  AdminActionsService,
  AdminActionUnavailableReason,
} from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { create } from "@bufbuild/protobuf";
import { answering } from "@/fixtures/overlay";
import { SHOP_SERVE, shopPack } from "@/fixtures/shop";
import { DEMO_ENVS } from "@/fixtures/shop/handlers/scope";
import type { FixturePack } from "@/fixtures/transport";

import { withSearch } from "../../Console/paths";
import { ConsolePreviewFrame } from "../../__preview__/PreviewShellFrame";
import type { AdminActionHrefs } from "../AdminActionBits";
import { AdminActionPanel } from "../AdminActionPanel";
import { AdminActionsList } from "../AdminActionsList";
import { AdminApprovalsSection } from "../AdminApprovalsSection";
import { BulkActionDialog } from "../BulkActionDialog";
import { createFixtureReader, FixtureReaderProvider } from "../../AuditedAccess/readerSession";
import { mapAction } from "@/services/controlPlane/adminActions/adminActionsApi";
import type { DbTable } from "@/services/controlPlane/observability/appDatabaseApi";
import { DEMO_DB_TABLES } from "@/fixtures/shop/shopStory";
import { AdminRunsList } from "../AdminRunsList";
import { CUSTOMER_ANSWER, CUSTOMER_PAGES, DELETE_DEVICE, FIND_CUSTOMERS, ISSUE_VOUCHER, LIST_VOUCHERS, LOOK_UP_CUSTOMER, RESTART_DEVICE, VOUCHERS_ANSWER } from "../__fixtures__/resultActions";

const BASE = "/forge-admin-actions-preview";
const SCHEMES = ["reliant", "professional-blue", "refined-neutral", "modern-teal", "slate", "purple-classic", "pure-black"] as const;
const CONTROL = "rounded-md border border-border bg-surface px-2 py-1 text-sm text-ink";
const SHOP = shopPack();

const ts = (ms: number) => ({ seconds: BigInt(Math.floor(ms / 1000)), nanos: 0 });
const schema = (properties: Record<string, unknown>, required: string[] = []) => JSON.stringify({ type: "object", properties, required });

interface PreviewAction {
  procedure: string;
  label: string;
  requiresApproval?: boolean;
  [field: string]: unknown;
}

function action(service: string, method: string, label: string, help: string, over: Record<string, unknown> = {}): PreviewAction {
  return {
    procedure: `/${service}/${method}`,
    service,
    method,
    label,
    help,
    roles: ["support"],
    confirm: AdminActionConfirm.CLICK,
    reason: AdminActionReason.REQUIRED,
    mutating: true,
    requestSchemaJson: schema({}),
    responseSchemaJson: schema({}),
    schemaDigest: "sha256:preview",
    workload: "api",
    invocable: true,
    ...over,
  };
}

const ACTIONS = [
  action("orders.v1.OrderService", "RefundOrder", "Refund order", "Refunds an order to the card it was paid with. The customer gets an email with the amount and the note.", {
    subject: "orders",
    fromRow: { order_id: "id" },
    hiddenFields: ["order_id"],
    supportsDryRun: true,
    bulkMaxRows: 500,
    requiresApproval: true,
    approvalsRequired: 1,
    roles: ["billing"],
    requestSchemaJson: schema(
      {
        order_id: { type: "string", description: "The order to refund.", examples: ["ord_8f2k"] },
        amount_cents: { type: "integer", description: "How much to refund, in cents. At most the order's total.", minimum: 1 },
        note: { type: "string", description: "Shown to the customer in the refund email." },
        notify: { type: "boolean", description: "Email the customer.", default: true },
      },
      ["order_id", "amount_cents"]
    ),
    responseSchemaJson: schema({ refund_id: { type: "string" }, card_number: { type: "string", "x-forge-redact": true } }),
  }),
  action("orders.v1.OrderService", "ResendReceipt", "Resend receipt", "Emails the order's receipt to its customer again.", {
    requestSchemaJson: schema({ order_id: { type: "string", description: "The order whose receipt to send." } }, ["order_id"]),
  }),
  action("users.v1.UserService", "DeleteUser", "Delete user", "Deletes a user and everything they own. This cannot be undone.", {
    dangerous: true,
    confirm: AdminActionConfirm.TYPED,
    requestSchemaJson: schema({ user_id: { type: "string", description: "The user to delete." } }, ["user_id"]),
  }),
  action("users.v1.UserService", "LookupUser", "Look up user", "Shows a user's account, plan and last sign-in.", {
    mutating: false,
    reason: AdminActionReason.OPTIONAL,
    invocable: false,
    whyNot: AdminActionUnavailableReason.NO_ROLE,
    roles: ["support_lead"],
  }),
  ...[FIND_CUSTOMERS, LOOK_UP_CUSTOMER, LIST_VOUCHERS, ISSUE_VOUCHER, RESTART_DEVICE, DELETE_DEVICE].map(({ requestSchema, responseSchema, ...rest }) =>
    action(rest.service, rest.method, rest.label, rest.help, { ...rest, requestSchemaJson: JSON.stringify(requestSchema), responseSchemaJson: JSON.stringify(responseSchema) })
  ),
  action(RESTART_DEVICE.service, "UnlockDevice", "Unlock device", "Clears a device's PIN.", {
    subject: "devices",
    fromRow: { device_id: "id" },
    roles: ["ops"],
    invocable: false,
    whyNot: AdminActionUnavailableReason.NO_ROLE,
  }),
];

/** What the app answers a run with, by method. */
function answerOf(method: string, body: Record<string, unknown>): unknown {
  switch (method) {
    case FIND_CUSTOMERS.method:
      return CUSTOMER_PAGES[body.pageToken ? 1 : 0];
    case LOOK_UP_CUSTOMER.method:
      return CUSTOMER_ANSWER;
    case LIST_VOUCHERS.method:
      return VOUCHERS_ANSWER;
    case RESTART_DEVICE.method:
      return { device: { id: body.deviceId, name: "till-2", status: "DEVICE_STATUS_ACTIVE", size: "standard" } };
    case ISSUE_VOUCHER.method:
      return { voucher: { ...body, id: "vch_1q9z", active: true, createdAt: new Date().toISOString() } };
    default:
      return { refund_id: "rf_3Kq9", amount_cents: 1500 };
  }
}

const RUNS = [
  { id: "01JF8PREVIEW0001", procedure: ACTIONS[0].procedure, label: "Refund order", status: AdminActionRunStatus.PENDING_APPROVAL, reason: "Double charge, ticket #4412", approval: { id: "a1", required: 1, status: "pending", expiresAt: ts(Date.now() + 3 * 3600_000), decisions: [] }, ago: 4 },
  { id: "01JF8PREVIEW0002", procedure: ACTIONS[1].procedure, label: "Resend receipt", status: AdminActionRunStatus.SUCCEEDED, reason: "Customer lost the email", ago: 32 },
  { id: "01JF8PREVIEW0003", procedure: ACTIONS[0].procedure, label: "Refund order", status: AdminActionRunStatus.SUCCEEDED, reason: "Checking the amount", dryRun: true, ago: 60 },
  { id: "01JF8PREVIEW0004", procedure: ACTIONS[2].procedure, label: "Delete user", status: AdminActionRunStatus.FAILED, reason: "GDPR erasure request", connectCode: "failed_precondition", errorMessage: "user has an open subscription", ago: 180 },
].map(({ ago, ...run }) => ({ ...run, environmentId: "env-prod", releaseId: "rel-42", workload: "api", via: "console", actor: { kind: "user", id: "u1", name: "ana@acme.test" }, createdAt: ts(Date.now() - ago * 60_000) }));

/** A batch of three refunds waiting for one approval that already has one of two. */
const BATCH_RUNS = [1, 2, 3].map((n) => ({
  id: `01JF8PREVIEWB00${n}`,
  environmentId: "env-prod",
  releaseId: "rel-42",
  workload: "api",
  procedure: ACTIONS[0].procedure,
  label: "Refund order",
  status: AdminActionRunStatus.PENDING_APPROVAL,
  reason: "Refunds for the orders the checkout outage double-charged (INC-231)",
  batchId: "batch-preview",
  via: "console",
  actor: { kind: "user", id: "u2", name: "ben@acme.test" },
  approval: { id: "a3", required: 2, status: "pending", expiresAt: ts(Date.now() + 20 * 3600_000), decisions: [{ userId: "u3", email: "cy@acme.test", decision: 1, reason: "Matches the incident list" }] },
  createdAt: ts(Date.now() - 12 * 60_000),
}));

/** The shop database's orders, as DescribeDatabase would answer it. */
const ORDERS_TABLE: DbTable = {
  schema: "public",
  name: "orders",
  kind: "table",
  estimatedRows: -1,
  comment: "",
  columns: DEMO_DB_TABLES.find((t) => t.name === "orders")!.columns.map(([name, pgType]) => ({ name, pgType, nullable: false, comment: "", isPrimaryKey: name === "id" })),
  primaryKey: ["id"],
  foreignKeys: [],
  referencedBy: [],
};

function overlay(caseId: string): FixturePack {
  const m = AdminActionsService.method;
  if (caseId === "not-served") {
    return answering("admin-actions.not-served", AdminActionsService, () => {
      throw new ConnectError("not implemented", Code.Unimplemented);
    });
  }
  let seq = 0;
  const batches = new Map<string, number>();
  return answering("admin-actions", [m.listAdminActions, m.listAdminActionRuns, m.invokeAdminAction, m.invokeAdminActionBatch, m.decideAdminActionRun, m.cancelAdminActionRun], (method, request) => {
    if (method === m.invokeAdminActionBatch) {
      const r = request as { procedure: string; items: { idempotencyKey: string }[]; dryRun: boolean; reason: string };
      const batchId = `batch-${++seq}`;
      batches.set(batchId, r.items.length);
      return {
        batchId,
        runs: r.items.map((item, i) => ({ id: `${batchId}-${i}`, environmentId: "env-staging", procedure: r.procedure, label: "Refund order", status: AdminActionRunStatus.QUEUED, dryRun: r.dryRun, reason: r.reason, batchId, idempotencyKey: item.idempotencyKey })),
      };
    }
    if (method === m.decideAdminActionRun || method === m.cancelAdminActionRun) {
      const r = request as { runId: string; decision?: number };
      const run = [...RUNS, ...BATCH_RUNS].find((candidate) => candidate.id === r.runId)!;
      return { run: { ...run, status: method === m.cancelAdminActionRun ? AdminActionRunStatus.CANCELLED : r.decision === 2 ? AdminActionRunStatus.DECLINED : AdminActionRunStatus.SUCCEEDED }, responseJson: "" };
    }
    if (method === m.listAdminActions) {
      const enabled = caseId !== "off";
      const actions = caseId === "none" ? [] : caseId === "blocked" ? ACTIONS.map((a) => ({ ...a, invocable: false, whyNot: AdminActionUnavailableReason.NO_GRANT })) : ACTIONS;
      return {
        enabled,
        releaseId: "rel-42",
        actions: enabled ? actions : [],
        callerRoles: ["support"],
        unavailableReason: caseId === "keys" ? AdminActionUnavailableReason.KEYS_NOT_DELIVERED : AdminActionUnavailableReason.UNSPECIFIED,
      };
    }
    if (method === m.listAdminActionRuns) {
      const r = request as { procedure?: string; batchId?: string; statuses: number[] };
      if (r.batchId) {
        // The background executor, done at once: one row in nine fails.
        return {
          runs: Array.from({ length: batches.get(r.batchId) ?? 0 }, (_, i) => ({
            id: `${r.batchId}-${i}`,
            environmentId: "env-staging",
            procedure: ACTIONS[0].procedure,
            label: "Refund order",
            batchId: r.batchId,
            status: i % 9 === 4 ? AdminActionRunStatus.FAILED : AdminActionRunStatus.SUCCEEDED,
            connectCode: i % 9 === 4 ? "failed_precondition" : "",
            errorMessage: i % 9 === 4 ? "order already refunded" : "",
          })),
        };
      }
      return { runs: [...BATCH_RUNS, ...RUNS].filter((run) => (!r.procedure || run.procedure === r.procedure) && (r.statuses.length === 0 || r.statuses.includes(run.status))) };
    }
    const r = request as { procedure: string; dryRun: boolean; reason: string; requestJson: string };
    const target = ACTIONS.find((a) => a.procedure === r.procedure)!;
    const pending = !!target.requiresApproval && !r.dryRun;
    return {
      run: {
        id: `01JF8PREVIEWRUN${++seq}`,
        environmentId: "env-prod",
        procedure: r.procedure,
        label: target.label,
        status: pending ? AdminActionRunStatus.PENDING_APPROVAL : AdminActionRunStatus.SUCCEEDED,
        dryRun: r.dryRun,
        reason: r.reason,
        approval: pending ? { id: "a2", required: 1, status: "pending", expiresAt: ts(Date.now() + 4 * 3600_000), decisions: [] } : undefined,
        createdAt: ts(Date.now()),
      },
      responseJson: pending ? "" : JSON.stringify(answerOf(r.procedure.split("/").pop() ?? "", JSON.parse(r.requestJson) as Record<string, unknown>)),
    };
  });
}

type PreviewSearch = { view?: string; action?: string; case?: string; dark?: string; scheme?: string };

export default function AdminActionsPreview() {
  const search = useSearch({ strict: false }) as PreviewSearch;
  const navigate = useNavigate();
  const caseId = search.case ?? "actions";
  const dark = !!search.dark && search.dark !== "0";
  const scheme = search.scheme ?? "reliant";
  const env = DEMO_ENVS[2];
  // One overlay per case: a new one is a new transport and cache, which remounts everything.
  const fixtures = useMemo(() => overlay(caseId), [caseId]);
  // The bulk view reads the view's rows as a reader would: a synthetic one, never the session's.
  const reader = useMemo(() => createFixtureReader(), []);

  useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
    document.documentElement.setAttribute("data-color-scheme", scheme);
  }, [dark, scheme]);

  const own = { case: search.case, dark: search.dark, scheme: search.scheme };
  const go = (next: Record<string, unknown>) => void navigate({ to: BASE, search: (prev: Record<string, unknown>) => ({ ...prev, ...next }), replace: true } as never);
  const hrefs: AdminActionHrefs = {
    list: () => withSearch(BASE, own),
    runs: () => withSearch(BASE, { ...own, view: "runs" }),
    action: (procedure) => withSearch(BASE, { ...own, action: procedure }),
  };

  return (
    <ConsolePreviewFrame
      key={caseId}
      page={search.action ? { kind: "admin-action", procedure: search.action } : { kind: "admin-actions" }}
      pack={SHOP}
      overlay={fixtures}
      serve={SHOP_SERVE}
      env={env.name}
      controls={
        <>
          <select data-testid="preview-case" value={caseId} onChange={(e) => go({ case: e.target.value === "actions" ? undefined : e.target.value })} className={CONTROL}>
            {["actions", "off", "not-served", "none", "keys", "blocked"].map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </select>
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
        </>
      }
    >
      <div className="space-y-4">
        {search.action ? (
          <AdminActionPanel env={env} procedure={search.action} hrefs={hrefs} />
        ) : (
          <>
            <PageHeader density="compact" title="Admin actions" subtitle="Run your app's own admin operations on an environment, with a reason and an audit record" className="mb-0" />
            <Tabs
              tabs={[
                { id: "actions", label: "Actions" },
                { id: "runs", label: "Runs" },
              ]}
              activeTab={search.view === "runs" ? "runs" : "actions"}
              onChange={(id) => go({ view: id === "runs" ? "runs" : undefined })}
            />
            {search.view === "runs" ? (
              <AdminRunsList env={env} hrefs={hrefs} />
            ) : search.view === "bulk" ? (
              <FixtureReaderProvider reader={reader}>
                <BulkActionDialog
                  env={DEMO_ENVS[1]}
                  database="shop"
                  table={ORDERS_TABLE}
                  search={{ db: "shop", table: "public.orders" }}
                  actions={ACTIONS.filter((a) => a.subject === "orders" || a.dangerous).map((a) => mapAction(create(AdminActionSchema, a as never)))}
                  releaseId="rel-42"
                  onClose={() => go({ view: undefined })}
                />
              </FixtureReaderProvider>
            ) : (
              <>
                <AdminApprovalsSection env={env} />
                <AdminActionsList env={env} hrefs={hrefs} />
              </>
            )}
          </>
        )}
      </div>
    </ConsolePreviewFrame>
  );
}
