/**
 * ReliantAISection — the managed-Reliant AI settings surface, rendered as the
 * "Reliant AI" tab of Billing (`/settings/billing?tab=ai`), which the Reliant
 * provider card in Settings → AI links to.
 *
 * This is the END-USER view of Reliant-issued LLM access + spend, ported from
 * admin-web's `(dashboard)/ai/page.tsx` but built on the PUBLIC RPCs only:
 *   - BillingService.GetCurrentUserWalletOverview  → credit balance
 *   - BillingService.GetCurrentUserReliantOverview → period spend / cap / models
 *   - LLMGatewayService.GetLLMSpend                → spend by model + usage rows
 *   - LLMGatewayService.ListLLMKeys / Create / Revoke / Rotate → key management
 *
 * Distinct from Settings → AI's providers, which manage the user's OWN
 * bring-your-own provider accounts and keys. There is no platform-admin data
 * here — admin-web's BillingAdminService cards are intentionally omitted; the
 * per-user GetLLMSpend gives the end-user the equivalent spend view.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import {
  CreditCard,
  KeyRound,
  Plus,
  RefreshCw,
  Trash2,
  Copy,
  Check,
  X,
} from "lucide-react";

import { cn } from "../../../lib/utils";
import Button from "@/components/forge-ui/button";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import DataTable from "@/components/forge-ui/data_table";
import {
  Card,
  CardHeader,
  CardTitle,
  CardContent,
  Badge,
  EmptyState,
} from "./ui";
import {
  reliantAIAvailable,
  type LLMKey,
  type LLMSpendEntry,
} from "../../../services/controlPlane/reliantAI";
import { formatCurrencyFromWalletFields } from "./billingUtils";
import { useGoToBilling } from "@/hooks/useGoToBilling";
import {
  useReliantOverview,
  useWalletOverview,
  useLLMKeys,
  useAvailableModels,
  useLLMSpend,
  useCreateLLMKey,
  useRevokeLLMKey,
  useRotateLLMKey,
} from "../../../hooks/useReliantAIQueries";
import { LLMKeyStatus } from "../../../gen/controlplane/controlplane/v1/shared_pb";
import { useActiveOrg } from "@/hooks/useOrgs";
import { getActiveOrgId } from "@/store/activeOrgStore";

// ---------------------------------------------------------------------------
// Formatting helpers (self-contained — reliant-web has no lib/billing).
// ---------------------------------------------------------------------------

const usd = (value: number): string =>
  new Intl.NumberFormat("en-US", {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(Number.isFinite(value) ? value : 0);

// The wallet balance is ONE number and billing already renders it. This page
// had its own nanos formatter, so a single balance was formatted by two
// independent functions that were free to disagree (they did, over $1,000:
// Intl groups thousands, the shared helper does not). Reuse, don't re-derive.
const usdFromNanos = formatCurrencyFromWalletFields;
const usdFromCents = (cents?: bigint): string => usd(Number(cents ?? 0n) / 100);

const formatModelLabel = (model?: string | null): string => {
  if (!model) return "—";
  return model
    .split("-")
    .map((part) => (part ? part.charAt(0).toUpperCase() + part.slice(1) : part))
    .join(" ");
};

const formatBudgetDuration = (duration?: string): string => {
  if (!duration) return "";
  const match = duration.match(/^(\d+)\s*([a-zA-Z]+)$/);
  if (!match) return duration;
  const [, n, unit] = match;
  const unitLabels: Record<string, string> = {
    d: "day",
    day: "day",
    days: "day",
    mo: "month",
    month: "month",
    months: "month",
    h: "hour",
    hour: "hour",
    w: "week",
    week: "week",
  };
  const label = unitLabels[unit] ?? unit;
  return `${n} ${label}${Number(n) === 1 ? "" : "s"}`;
};

const formatTimestamp = (ts?: { seconds: bigint; nanos: number }): string => {
  if (!ts?.seconds) return "—";
  return new Date(Number(ts.seconds) * 1000).toLocaleDateString("en-US", {
    year: "numeric",
    month: "short",
    day: "numeric",
  });
};

const toDateParam = (d: Date): string => d.toISOString().slice(0, 10);

interface KeyStatusMeta {
  label: string;
  variant: "success" | "error" | "neutral";
  isActive: boolean;
}

const keyStatusMeta = (status: LLMKeyStatus): KeyStatusMeta => {
  switch (status) {
    case LLMKeyStatus.LLM_KEY_STATUS_ACTIVE:
      return { label: "Active", variant: "success", isActive: true };
    case LLMKeyStatus.LLM_KEY_STATUS_REVOKED:
      return { label: "Revoked", variant: "error", isActive: false };
    case LLMKeyStatus.LLM_KEY_STATUS_EXPIRED:
      return { label: "Expired", variant: "neutral", isActive: false };
    default:
      return { label: "Unknown", variant: "neutral", isActive: false };
  }
};

// ---------------------------------------------------------------------------
// Section shell — gates on cloud availability so the hooks below never fire
// (and never throw from getControlPlaneClient) in a non-cloud build.
// ---------------------------------------------------------------------------

export function ReliantAISection() {
  if (!reliantAIAvailable) {
    return (
      <div className="space-y-6">
        <EmptyState
          icon={KeyRound}
          title="Cloud not configured"
          description="Reliant AI management is only available when this app is connected to a Reliant control plane."
        />
      </div>
    );
  }
  return <OrgReliantAIPanel />;
}

function OrgReliantAIPanel() {
  const orgId = useActiveOrg().activeOrgId ?? "";
  return <ReliantAIPanel key={orgId} orgId={orgId} />;
}

function ReliantAIPanel({ orgId }: { orgId: string }) {
  const live = useRef(true);
  // A newer secret operation owns the reveal even inside the same org.
  const secretOperation = useRef(0);
  useEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const [createOpen, setCreateOpen] = useState(false);
  // The key a Revoke or Rotate is waiting on the user to confirm.
  const [confirming, setConfirming] = useState<{ action: "revoke" | "rotate"; key: LLMKey } | null>(null);
  const [revealedKey, setRevealedKey] = useState<{
    name: string;
    secret: string;
    kind: "created" | "rotated";
  } | null>(null);

  const goToBilling = useGoToBilling("reliant-ai");
  const overviewQ = useReliantOverview();
  const walletQ = useWalletOverview();

  const overview = overviewQ.data;
  const wallet = walletQ.data;
  const entitlement = overview?.entitlement;

  const { startDate, endDate } = useMemo(() => {
    const end = new Date();
    const start = new Date(end);
    start.setDate(end.getDate() - 30);
    return { startDate: toDateParam(start), endDate: toDateParam(end) };
  }, []);

  const keysQ = useLLMKeys(orgId);
  const spendQ = useLLMSpend({ orgId, startDate, endDate });
  const modelsQ = useAvailableModels(orgId, createOpen);

  const createMut = useCreateLLMKey();
  const revokeMut = useRevokeLLMKey(orgId);
  const rotateMut = useRotateLLMKey(orgId);

  const keys: LLMKey[] = keysQ.data ?? [];
  const spendEntries: LLMSpendEntry[] = useMemo(
    () => spendQ.data?.entries ?? [],
    [spendQ.data],
  );
  const totalSpend = spendQ.data?.totalSpend ?? 0;
  const allowedModels = entitlement?.allowedModels ?? [];

  // Spend-by-model rollup — the end-user analog of admin's provider breakdown.
  const spendByModel = useMemo(() => {
    const byModel = new Map<string, { spend: number; requests: number }>();
    for (const entry of spendEntries) {
      const bucket = byModel.get(entry.model) ?? { spend: 0, requests: 0 };
      bucket.spend += entry.spend;
      bucket.requests += Number(entry.requests ?? 0n);
      byModel.set(entry.model, bucket);
    }
    return [...byModel.entries()]
      .map(([model, v]) => ({ model, ...v }))
      .sort((a, b) => b.spend - a.spend);
  }, [spendEntries]);

  const loading = overviewQ.isLoading || walletQ.isLoading;
  const balanceNanos = wallet?.wallet?.balanceUsdNanos;
  const hasFunds = balanceNanos != null && BigInt(balanceNanos) > 0n;
  const fatalError =
    overviewQ.error && walletQ.error
      ? (overviewQ.error as Error).message || "Failed to load Reliant AI data."
      : "";

  const handleRevoke = (key: LLMKey) => setConfirming({ action: "revoke", key });
  const handleRotate = (key: LLMKey) => setConfirming({ action: "rotate", key });

  const revoke = (key: LLMKey) => revokeMut.mutate(key.id);

  const rotate = async (key: LLMKey) => {
    const operation = ++secretOperation.current;
    let res;
    try {
      res = await rotateMut.mutateAsync({ keyId: key.id });
    } catch {
      return; // rotateMut.error is on the page
    }
    if (!live.current || (getActiveOrgId() ?? "") !== orgId || secretOperation.current !== operation) return;
    setRevealedKey({ name: key.name, secret: res.plaintextKey, kind: "rotated" });
  };

  return (
    <div className="space-y-6">
      <p className="text-sm text-muted-foreground">
        Your Reliant-issued AI access: the models you can use, your credit balance, spend, and LLM keys.
      </p>

      {fatalError && (
        <div className="rounded-md border border-destructive/20 bg-destructive/10 p-3 text-sm text-destructive-ink">
          {fatalError}
        </div>
      )}

      {rotateMut.error && (
        <div
          role="alert"
          className="rounded-md border border-destructive/20 bg-destructive/10 p-3 text-sm text-destructive-ink"
        >
          The key was not rotated. {rotateMut.error.message}
        </div>
      )}

      {/* Without funds every card below reads as empty — zero balance, no
          spend, no keys — which looks like a broken page rather than an
          unfunded account. Say which it is, and point at the two ways out
          (redeem below, or billing) instead of leaving the user to guess. */}
      {!loading && !hasFunds && (
        <div className="rounded-md border border-border bg-card p-3 text-sm">
          <p className="font-medium text-foreground">
            Reliant AI has no credit yet
          </p>
          <p className="mt-1 text-muted-foreground">
            Redeem a coupon code below, or{" "}
            {/* Through the shared helper, not a bare navigate. The two bare
                ones this replaced reached billing without `tab=plans`, without
                `from`, and without `returnTo` — so a user sent from here
                landed on a dashboard with no memory of why they came. */}
            <button
              type="button"
              onClick={goToBilling}
              className="underline underline-offset-2 hover:text-foreground"
            >
              add credit
            </button>{" "}
            on the billing page. Until then, requests through Reliant will be
            declined.
          </p>
        </div>
      )}

      {revealedKey && (
        <RevealedKeyBanner
          name={revealedKey.name}
          secret={revealedKey.secret}
          kind={revealedKey.kind}
          onDismiss={() => setRevealedKey(null)}
        />
      )}

      {loading ? (
        <div className="text-sm text-muted-foreground">
          Loading Reliant AI access…
        </div>
      ) : !overview && !wallet ? (
        <EmptyState
          icon={KeyRound}
          title="No access data"
          description="We could not load your AI access and billing configuration. Try again in a moment."
        />
      ) : (
        <>
          {/* Balance + spend summary */}
          <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
            <Card>
              <CardHeader>
                <CardTitle>Credit balance</CardTitle>
              </CardHeader>
              <CardContent>
                <p className="text-3xl font-semibold text-foreground">
                  {usdFromNanos(wallet?.wallet?.balanceUsdNanos)}
                </p>
                <p className="mt-1 text-sm text-muted-foreground">
                  Available account credits
                </p>
                {allowedModels.length > 0 && (
                  <div className="mt-4">
                    <p className="text-xs font-medium text-muted-foreground">
                      Available models
                    </p>
                    <div className="mt-2 flex flex-wrap gap-1.5">
                      {allowedModels.map((m) => (
                        <Badge key={m} label={formatModelLabel(m)} variant="info" />
                      ))}
                    </div>
                  </div>
                )}
                {/* READ-ONLY. This used to carry its own RedeemCouponForm as a
                    deliberate "secondary" — reasonable while billing's own
                    redemption sat behind a disclosure inside a usage card.
                    Billing's credit band now leads with a redeem action at
                    equal prominence to "Add credit", so a second box here is
                    duplication and, worse, a second answer to "where do I put
                    my code" that reports only half the outcome: a code can land
                    as machine minutes, and this page has no machine minutes to
                    show it in.

                    The balance stays, because a user staring at an empty AI
                    balance should not have to navigate away to learn why. Only
                    the ACTION moved. */}
                <div className="mt-6 border-t border-border pt-4">
                  <p className="text-xs text-muted-foreground">
                    Credit is added on{" "}
                    <button
                      type="button"
                      onClick={goToBilling}
                      className="underline underline-offset-2 hover:text-foreground"
                    >
                      Billing
                    </button>
                    , which is also where coupon codes are redeemed — one code
                    can add credit or machine hours, and that page shows both.
                  </p>
                </div>
              </CardContent>
            </Card>

            <Card>
              <CardHeader>
                <div className="flex items-center gap-3">
                  <div className="rounded-lg bg-muted p-2 text-foreground">
                    <CreditCard className="h-5 w-5" />
                  </div>
                  <CardTitle>AI spend (last 30 days)</CardTitle>
                </div>
              </CardHeader>
              <CardContent>
                <p className="text-3xl font-semibold text-foreground">
                  {usd(totalSpend)}
                </p>
                {/* ── "Monthly cap" and "Remaining" were DELETED here, and must
                    not be reinstated from the proto fields, which are still on
                    the wire and still look inviting.

                    They rendered `monthly_spend_cap_cents`, and that field
                    enforces NOTHING. It is assigned in exactly one place in
                    control-plane — `MonthlySpendCapCents: -1` in
                    resolveCurrentUserReliantEntitlement — and never
                    overwritten, so `spend_cap_unlimited` is unconditionally
                    true, `remaining_spend_cents` unconditionally 0, and
                    `spend_cap_reached` can never fire. Nothing in
                    internal/llmproxy or internal/enforcement reads the field at
                    all: the proxy is the single choke point for LLM traffic and
                    it gates on WALLET BALANCE.

                    So the tiles read "Unlimited" forever beside a "Remaining"
                    that was structurally meaningless. A cap shown as unlimited
                    invites the reading that some other value WOULD be enforced,
                    which is not true of this field — and the residue of the
                    retired per-plan cap model (max_llm_spend_monthly, still in
                    plans.yaml) is not a reason to keep claiming one.

                    Reliant AI is passthrough at no markup, so the honest
                    ceiling is the user's own: auto-recharge's mandatory
                    max_per_month_cents on the Billing page, which we DO honour.
                    That is what the pointer below names. */}
                <p className="mt-4 text-sm text-muted-foreground">
                  Spent this period:{" "}
                  <span className="font-medium text-foreground">
                    {usdFromCents(overview?.currentPeriodSpendCents)}
                  </span>
                </p>
                <p className="mt-4 border-t border-border pt-3 text-xs text-muted-foreground">
                  Reliant AI is billed straight through to the provider at no
                  markup, so your spend is bounded by your credit rather than by
                  a plan limit. To put a ceiling on it, set a monthly limit for
                  automatic top-ups on the Billing page.
                </p>
              </CardContent>
            </Card>
          </div>

          {/* Spend by model */}
          <Card>
            <CardHeader>
              <CardTitle>Spend by model</CardTitle>
            </CardHeader>
            <CardContent>
              {spendQ.isLoading ? (
                <p className="text-sm text-muted-foreground">Loading spend…</p>
              ) : spendByModel.length === 0 ? (
                <p className="text-sm text-muted-foreground">
                  No AI spend recorded in the last 30 days.
                </p>
              ) : (
                <div className="forge-ui">
                  <DataTable<{ model: string; row: (typeof spendByModel)[number] }>
                    ariaLabel="Spend by model"
                    columns={[
                      { key: "model", header: "Model", className: "font-medium", render: (_, { row }) => formatModelLabel(row.model) },
                      {
                        key: "requests",
                        header: "Requests",
                        numeric: true,
                        className: "text-muted-foreground",
                        render: (_, { row }) => row.requests.toLocaleString("en-US"),
                      },
                      { key: "spend", header: "Spend", numeric: true, className: "text-muted-foreground", render: (_, { row }) => usd(row.spend) },
                    ]}
                    data={spendByModel.map((row) => ({ model: row.model, row }))}
                    getRowKey={(r) => r.model}
                  />
                </div>
              )}
            </CardContent>
          </Card>

          {/* Recent usage */}
          <Card>
            <CardHeader>
              <CardTitle>Recent usage</CardTitle>
            </CardHeader>
            <CardContent>
              {spendQ.isLoading ? (
                <p className="text-sm text-muted-foreground">Loading usage…</p>
              ) : spendEntries.length === 0 ? (
                <p className="text-sm text-muted-foreground">
                  No AI usage yet. Your first request will appear here.
                </p>
              ) : (
                // No "Period" column. It rendered `formatTimestamp(e.periodStart)`,
                // and GetLLMSpend does not populate period_start — entries are
                // aggregated per (key, model) across the whole requested range,
                // so there is no per-entry period to show. The range is the same
                // for every row and belongs in the card header.
                <div className="forge-ui">
                  <DataTable<{ key: string; e: (typeof spendEntries)[number] }>
                    ariaLabel="Recent usage"
                    columns={[
                      { key: "keyName", header: "Key", className: "font-medium", render: (_, { e }) => e.keyName || e.keyId || "—" },
                      { key: "model", header: "Model", className: "text-muted-foreground", render: (_, { e }) => formatModelLabel(e.model) },
                      {
                        key: "requests",
                        header: "Requests",
                        numeric: true,
                        className: "text-muted-foreground",
                        render: (_, { e }) => Number(e.requests ?? 0n).toLocaleString("en-US"),
                      },
                      { key: "spend", header: "Spend", numeric: true, className: "text-muted-foreground", render: (_, { e }) => usd(e.spend) },
                    ]}
                    data={spendEntries.map((e, i) => ({ key: `${e.keyId}-${e.model}-${i}`, e }))}
                    getRowKey={(r) => r.key}
                  />
                </div>
              )}
            </CardContent>
          </Card>

          {/* LLM keys */}
          <LLMKeysCard
            orgId={orgId}
            keys={keys}
            loading={keysQ.isLoading}
            error={keysQ.error ? (keysQ.error as Error).message : ""}
            revoking={revokeMut.isPending ? revokeMut.variables ?? null : null}
            rotating={rotateMut.isPending}
            createOpen={createOpen}
            onToggleCreate={() => setCreateOpen((v) => !v)}
            availableModels={
              modelsQ.data && modelsQ.data.length > 0
                ? modelsQ.data
                : allowedModels
            }
            creating={createMut.isPending}
            onCreate={async (args) => {
              const operation = ++secretOperation.current;
              const res = await createMut.mutateAsync({ orgId, ...args });
              if (!live.current || (getActiveOrgId() ?? "") !== orgId || secretOperation.current !== operation) return;
              setCreateOpen(false);
              setRevealedKey({
                name: args.name,
                secret: res.plaintextKey,
                kind: "created",
              });
            }}
            onRevoke={handleRevoke}
            onRotate={handleRotate}
          />
        </>
      )}
      <ConfirmationDialog
        open={confirming !== null}
        title={
          confirming?.action === "rotate" ? `Rotate "${confirming.key.name}"?` : `Revoke "${confirming?.key.name ?? ""}"?`
        }
        description={
          confirming?.action === "rotate"
            ? "A new secret is issued immediately and the old one stops working. Update your integrations with the new one."
            : "Anything using this key stops working at once. This can't be undone."
        }
        confirmLabel={confirming?.action === "rotate" ? "Rotate key" : "Revoke key"}
        variant={confirming?.action === "rotate" ? "warning" : "danger"}
        onConfirm={() => {
          const pending = confirming;
          setConfirming(null);
          if (!pending) return;
          if (pending.action === "revoke") revoke(pending.key);
          else void rotate(pending.key);
        }}
        onCancel={() => setConfirming(null)}
      />
    </div>
  );
}

// ---------------------------------------------------------------------------
// One-time plaintext secret reveal.
// ---------------------------------------------------------------------------

function RevealedKeyBanner({
  name,
  secret,
  kind,
  onDismiss,
}: {
  name: string;
  secret: string;
  kind: "created" | "rotated";
  onDismiss: () => void;
}) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(secret);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      /* clipboard unavailable — user can select manually */
    }
  };
  return (
    <div className="rounded-lg border border-primary/40 bg-primary/10 p-4">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="text-sm font-semibold text-foreground">
            {kind === "created" ? "Key created" : "Key rotated"}: {name}
          </p>
          <p className="mt-1 text-xs text-muted-foreground">
            Copy this secret now — it is shown once and cannot be retrieved
            again.
          </p>
          <code className="mt-2 block break-all rounded-md bg-background px-3 py-2 font-mono text-xs text-foreground">
            {secret}
          </code>
        </div>
        <button
          type="button"
          onClick={onDismiss}
          aria-label="Dismiss"
          className="text-muted-foreground hover:text-foreground"
        >
          <X className="h-4 w-4" />
        </button>
      </div>
      <div className="mt-3 flex justify-end">
        <Button variant="outline" size="md" onClick={copy} leftIcon={copied ? <Check /> : <Copy />}>
          {copied ? "Copied" : "Copy secret"}
        </Button>
      </div>
    </div>
  );
}

// ---------------------------------------------------------------------------
// LLM keys card: list + inline create form + rotate/revoke actions.
// ---------------------------------------------------------------------------

interface LLMKeysCardProps {
  orgId: string;
  keys: LLMKey[];
  loading: boolean;
  error: string;
  revoking: string | null;
  rotating: boolean;
  createOpen: boolean;
  onToggleCreate: () => void;
  availableModels: string[];
  creating: boolean;
  onCreate: (args: {
    name: string;
    models: string[];
    maxBudget?: number;
    budgetDuration?: string;
  }) => Promise<void>;
  onRevoke: (key: LLMKey) => void;
  onRotate: (key: LLMKey) => void;
}

function LLMKeysCard({
  orgId,
  keys,
  loading,
  error,
  revoking,
  rotating,
  createOpen,
  onToggleCreate,
  availableModels,
  creating,
  onCreate,
  onRevoke,
  onRotate,
}: LLMKeysCardProps) {
  if (!orgId) return null;
  return (
    <Card>
      <CardHeader>
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <CardTitle>LLM keys</CardTitle>
            <p className="mt-1 text-sm text-muted-foreground">
              Reliant-managed keys for your account. Use these with the OpenAI /
              Anthropic / Vertex SDKs via the Reliant gateway.
            </p>
          </div>
          <Button onClick={onToggleCreate} variant={createOpen ? "outline" : "primary"} size="xl" leftIcon={<Plus />}>
            {createOpen ? "Cancel" : "Create key"}
          </Button>
        </div>
      </CardHeader>
      <CardContent>
        {error && (
          <div className="mb-4 rounded-md border border-destructive/20 bg-destructive/10 px-3 py-2 text-sm text-destructive-ink">
            {error}
          </div>
        )}

        {createOpen && (
          <CreateKeyForm
            availableModels={availableModels}
            creating={creating}
            onCreate={onCreate}
          />
        )}

        {loading ? (
          <p className="text-sm text-muted-foreground">Loading keys…</p>
        ) : keys.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No LLM keys yet. Create one to start proxying requests through the
            Reliant gateway.
          </p>
        ) : (
          <div className="forge-ui">
            <DataTable<{ id: string; k: LLMKey }>
              ariaLabel="LLM keys"
              columns={[
                { key: "name", header: "Name", className: "font-medium", render: (_, { k }) => k.name },
                {
                  key: "status",
                  header: "Status",
                  render: (_, { k }) => {
                    const status = keyStatusMeta(k.status);
                    return <Badge label={status.label} variant={status.variant} />;
                  },
                },
                {
                  key: "budget",
                  header: "Budget",
                  className: "text-muted-foreground",
                  render: (_, { k }) => {
                    if (k.maxBudget === undefined) return "—";
                    const dur = formatBudgetDuration(k.budgetDuration);
                    const amount = usd(k.maxBudget);
                    return dur ? `${amount} / ${dur}` : amount;
                  },
                },
                { key: "spend", header: "Spend", className: "text-muted-foreground", render: (_, { k }) => (k.spend !== undefined ? usd(k.spend) : "—") },
                { key: "created", header: "Created", className: "text-muted-foreground", render: (_, { k }) => formatTimestamp(k.createdAt) },
                {
                  key: "actions",
                  header: "Actions",
                  srHeader: true,
                  className: "text-right",
                  render: (_, { k }) =>
                    keyStatusMeta(k.status).isActive && (
                      <div className="flex justify-end gap-2">
                        <Button variant="outline" size="md" onClick={() => onRotate(k)} disabled={rotating} leftIcon={<RefreshCw />}>
                          Rotate
                        </Button>
                        <Button variant="outline" size="md" onClick={() => onRevoke(k)} disabled={revoking === k.id} leftIcon={<Trash2 />}>
                          Revoke
                        </Button>
                      </div>
                    ),
                },
              ]}
              data={keys.map((k) => ({ id: k.id, k }))}
              getRowKey={(r) => r.id}
            />
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function CreateKeyForm({
  availableModels,
  creating,
  onCreate,
}: {
  availableModels: string[];
  creating: boolean;
  onCreate: (args: {
    name: string;
    models: string[];
    maxBudget?: number;
    budgetDuration?: string;
  }) => Promise<void>;
}) {
  const [name, setName] = useState("");
  const [selectedModels, setSelectedModels] = useState<string[]>([]);
  const [budget, setBudget] = useState("");
  const [duration, setDuration] = useState("30d");
  const [formError, setFormError] = useState("");

  const toggleModel = (m: string) =>
    setSelectedModels((prev) =>
      prev.includes(m) ? prev.filter((x) => x !== m) : [...prev, m],
    );

  const submit = async () => {
    setFormError("");
    if (!name.trim()) {
      setFormError("A key name is required.");
      return;
    }
    const parsedBudget = budget.trim() ? Number(budget) : undefined;
    if (parsedBudget !== undefined && (Number.isNaN(parsedBudget) || parsedBudget < 0)) {
      setFormError("Budget must be a non-negative number.");
      return;
    }
    try {
      await onCreate({
        name: name.trim(),
        models: selectedModels,
        maxBudget: parsedBudget,
        budgetDuration: parsedBudget !== undefined ? duration : "",
      });
      setName("");
      setSelectedModels([]);
      setBudget("");
    } catch (err) {
      setFormError(err instanceof Error ? err.message : "Failed to create key.");
    }
  };

  return (
    <div className="mb-4 space-y-4 rounded-lg border border-border/60 bg-background p-4">
      <div className="space-y-2">
        <label className="text-sm font-medium text-foreground">Key name</label>
        <input
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="e.g. production-agent"
          className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:ring-2 focus:ring-ring"
        />
      </div>

      <div className="space-y-2">
        <label className="text-sm font-medium text-foreground">
          Models{" "}
          <span className="font-normal text-muted-foreground">
            (leave empty for all allowed models)
          </span>
        </label>
        {availableModels.length === 0 ? (
          <p className="text-xs text-muted-foreground">
            No model list available — the key will allow all plan models.
          </p>
        ) : (
          <div className="flex flex-wrap gap-2">
            {availableModels.map((m) => {
              const active = selectedModels.includes(m);
              return (
                <button
                  key={m}
                  type="button"
                  onClick={() => toggleModel(m)}
                  className={cn(
                    "rounded-full border px-3 py-1 text-xs font-medium transition-colors",
                    active
                      ? "border-primary bg-primary/10 text-primary-ink"
                      : "border-border bg-background text-muted-foreground hover:bg-muted",
                  )}
                >
                  {formatModelLabel(m)}
                </button>
              );
            })}
          </div>
        )}
      </div>

      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <div className="space-y-2">
          <label className="text-sm font-medium text-foreground">
            Budget (USD, optional)
          </label>
          <input
            value={budget}
            onChange={(e) => setBudget(e.target.value)}
            inputMode="decimal"
            placeholder="e.g. 25"
            className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:ring-2 focus:ring-ring"
          />
        </div>
        <div className="space-y-2">
          <label className="text-sm font-medium text-foreground">
            Budget period
          </label>
          <select
            value={duration}
            onChange={(e) => setDuration(e.target.value)}
            disabled={!budget.trim()}
            className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm text-foreground focus:ring-2 focus:ring-ring disabled:opacity-50"
          >
            <option value="1d">Daily</option>
            <option value="7d">Weekly</option>
            <option value="30d">Monthly</option>
          </select>
        </div>
      </div>

      {formError && <p className="text-sm text-destructive-ink">{formError}</p>}

      <div className="flex justify-end">
        <Button onClick={submit} loading={creating} disabled={creating} size="xl" leftIcon={<Plus />}>
          Create key
        </Button>
      </div>
    </div>
  );
}
