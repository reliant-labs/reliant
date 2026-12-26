import { useEffect, useRef, useState } from "react";
import { useActiveOrg } from "@/hooks/useOrgs";
import { useUsageBillingCheckout } from "@/hooks/useCloudBillingQueries";
import { useGetCurrentUserUsageBilling } from "@/hooks/controlplane/billing-service-hooks_gen";
import { openCheckout } from "@/lib/stripeCheckout";
import { isDesktopUpdateRequired } from "@/lib/desktopUpdate";
import { UsageBillingCard } from "./UsageBillingCard";
import { usageBillingReturnUrls } from "./usageBillingCheckout";
import { hostedRateLines, hostingMinimumLine, launchCreditLine } from "@/components/Billing/priceFormat";
import { HostingBudgetEditor } from "./HostingBudgetEditor";
import { clearHostingCheckout, hostingCheckoutStarted, HostingActivatedNotice, markHostingCheckoutStarted, queuedDeployNames } from "./HostingActivatedNotice";
import { useOrgHostingUsageSummary } from "./hostingBillingQueries";
import { useQueuedDeployStore } from "@/store/queuedDeployStore";

const CHECKOUT_FAILED = "Checkout could not be completed. Check billing status and review the policy before retrying.";

export function UsageBillingPanel() {
  const org = useActiveOrg();
  // Remount consent on organization change: authorization never follows a switch.
  return org.active ? <OrgUsageBillingPanel key={org.active.id} orgId={org.active.id} canManage={org.active.role === "owner" || org.active.role === "admin"} />
    : <p role="status">{org.error ? "Could not verify your organization. Reliant Cloud checkout is unavailable." : "Resolving organization for Reliant Cloud billing…"}</p>;
}

function OrgUsageBillingPanel({ orgId, canManage }: { orgId: string; canManage: boolean }) {
  const state = useGetCurrentUserUsageBilling({ orgId }, {
    enabled: !!orgId,
    staleTime: 10_000,
    refetchOnWindowFocus: true,
  });
  const checkout = useUsageBillingCheckout();
  const [handoffError, setHandoffError] = useState<string | null>(null);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  const refetch = state.refetch;
  const pending = state.data?.agreement?.status === "pending";
  // Bounded polling while webhook verification is in flight; manual refresh remains.
  useEffect(() => {
    if (!pending) return;
    const interval = setInterval(() => void refetch(), 2000);
    const stop = setTimeout(() => clearInterval(interval), 60_000);
    return () => { clearInterval(interval); clearTimeout(stop); };
  }, [pending, refetch]);
  const active = state.data?.agreement?.status === "active";
  // A checkout this browser started for this org, now verified by the server.
  const [activatedNotice, setActivatedNotice] = useState(() => hostingCheckoutStarted(orgId));
  // Spend so far: lowering the budget below it pauses deploys at once, so the editor warns.
  const summary = useOrgHostingUsageSummary(active && canManage ? orgId : null);
  // Deploys this session saw waiting on billing: what turning it on sends out.
  const watched = useQueuedDeployStore((store) => store.watched);
  const waiting = queuedDeployNames(watched, orgId);
  return <div id="app-hosting" className="flex flex-col gap-4">
    {active && activatedNotice && <HostingActivatedNotice orgId={orgId} onDismiss={() => { clearHostingCheckout(orgId); setActivatedNotice(false); }} />}
    <UsageBillingCard
    budgetControl={active ? <HostingBudgetEditor
      orgId={orgId}
      budgetCents={state.data!.agreement!.infraBudgetCents}
      policyVersion={state.data?.policyVersion ?? ""}
      canManage={canManage}
      spentCents={summary.data ? Number(summary.data.spentCents) : null}
    /> : undefined}
    key={`${state.data?.policyVersion ?? "loading"}:${state.data?.agreement?.id ?? "new"}`}
    enabled={state.data?.enabled ?? false}
    policyVersion={state.data?.policyVersion ?? ""}
    agreement={state.data?.agreement}
    // Dollars in the units the price list sells in. The allowances, the
    // minimum and the credit are the server's, never this client's.
    rates={hostedRateLines(state.data?.rates ?? [])}
    minimumLine={hostingMinimumLine(state.data?.minimumMonthlyCents, state.data?.includedUsageCents)}
    creditLine={launchCreditLine(state.data?.launchCredit, active)}
    waitingDeploys={waiting}
    canManage={canManage}
    isLoading={state.isLoading}
    error={state.error ? "Could not verify Reliant Cloud billing. Try again before authorizing usage." : handoffError ?? (checkout.error ? CHECKOUT_FAILED : undefined)}
    isSubmitting={checkout.isPending}
    onRetry={() => { checkout.reset(); setHandoffError(null); void refetch(); }}
    onCheckout={async consent => {
      // Capture the org the user authorized; never resolve a different one after await.
      const urls = usageBillingReturnUrls();
      try {
        const response = await checkout.mutateAsync({ ...consent, orgId, ...urls });
        if (!mounted.current) return; // An org switch must not open the old org's checkout.
        if (!response.checkoutUrl) throw new Error("Checkout URL unavailable");
        markHostingCheckoutStarted(orgId);
        setActivatedNotice(true);
        await openCheckout(response.checkoutUrl, urls.successUrl);
        if (mounted.current) void refetch(); // An outcome is never proof of funding.
      } catch (err) {
        // An outdated desktop app cannot host checkout; say so instead of the generic failure.
        if (mounted.current) setHandoffError(isDesktopUpdateRequired(err) ? err.message : CHECKOUT_FAILED);
      }
    }}
  /></div>;
}
