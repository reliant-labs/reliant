import { useState, type ReactNode } from "react";
import { MachineSaleContext } from "@/lib/machine-sale-terms";
import type { GetMachinePricingReadinessResponse } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { useGetMachinePricingReadiness } from "@/hooks/controlplane/billing-service-hooks_gen";
import { useActiveOrg } from "@/hooks/useOrgs";
import { exactCentsLabel, parseRational } from "@/lib/exact-rational";
import Button from "@/components/forge-ui/button";
import { formatSizeLabel } from "@/components/Settings/cloud/billingUtils";
import { MachinePlanChange } from "./MachinePlanChange";
import { friendlyCheckoutHolds } from "./holdReasons";
import { formatPrice } from "./priceFormat";
import { SandboxSaleUnavailable } from "./sandboxSaleAvailability";

const TERMS_URL = "https://reliantlabs.io/terms";

interface MachineSaleConsentProps {
  planId: string;
  children: (monthlyPriceCents?: number) => ReactNode;
  /**
   * The free way forward when machine checkout cannot proceed (pricing
   * unreachable, held, or the organization unverified): onboarding passes
   * "use your own computer instead". Without it the screen offers only a retry.
   */
  onUseOwnComputer?: () => void;
  /** An existing subscriber's plan change finished (its Done button). */
  onPlanChanged?: () => void;
}

/**
 * New paid checkout. An organization that already has a machine subscription
 * is never sold a second one: it gets the plan change (MachinePlanChange,
 * an upgrade now or a switch at the next period) instead.
 */
export function MachineSaleConsent({ planId, children, onUseOwnComputer, onPlanChanged }: MachineSaleConsentProps) {
  const org = useActiveOrg();
  // "Not verified" is only true once the org list has answered. While it loads
  // that sentence flashed on every checkout, and a failed read left it there as
  // a dead end with no retry.
  if (!org.active && org.isLoading) return <p role="status" className="text-sm text-muted-foreground">Loading your organization…</p>;
  if (!org.active && org.error) return <CheckoutUnavailable role="alert" message="We couldn't load your organization just now." onRetry={org.refetch} onUseOwnComputer={onUseOwnComputer} />;
  if (!org.active) return <CheckoutUnavailable message="Sandboxes can be bought once your organization is verified." onUseOwnComputer={onUseOwnComputer} />;
  return <OrgMachineSale key={`${org.active.id}:${planId}`} orgId={org.active.id} planId={planId} canManage={["owner", "admin"].includes(org.active.role)} onUseOwnComputer={onUseOwnComputer} onPlanChanged={onPlanChanged}>{children}</OrgMachineSale>;
}
function OrgMachineSale({ orgId, planId, canManage, children, onUseOwnComputer, onPlanChanged }: { orgId: string; planId: string; canManage: boolean; children: (monthlyPriceCents?: number) => ReactNode; onUseOwnComputer?: () => void; onPlanChanged?: () => void }) {
  const readiness = useGetMachinePricingReadiness({ orgId, planId, pricingVersion: "" }, { enabled: !!orgId, retry: false, staleTime: 0 });
  const retry = () => void readiness.refetch();
  if (readiness.error) return <CheckoutUnavailable role="alert" message="We couldn't load machine pricing just now." onRetry={retry} onUseOwnComputer={onUseOwnComputer} />;
  if (readiness.isPending) return <p role="status" className="text-sm text-muted-foreground">Loading machine pricing…</p>;
  const terms = readiness.data;
  // A verified existing-period boundary is scoped to this org. The legacy
  // subscription read has no org_id and must not decide another org's phase.
  // The readiness answer carries `effectivePeriodStart` for an organization
  // that already has a machine subscription: it changes plan (ChangeMachinePlan),
  // it never mounts the new-subscription payment.
  if (terms?.effectivePeriodStart && terms.effectivePeriodStart.seconds > 0n) return <MachinePlanChange planId={planId} onDone={onPlanChanged} />;
  if (!terms) return <CheckoutUnavailable message="Machine pricing is unavailable right now." onRetry={retry} onUseOwnComputer={onUseOwnComputer} />;
  return <NewSale key={`${terms.pricingVersion}:${terms.termsSha256}`} orgId={orgId} planId={planId} canManage={canManage} terms={terms} onRetry={retry} onUseOwnComputer={onUseOwnComputer}>{children}</NewSale>;
}

function CheckoutUnavailable({ message, role = "status", onRetry, onUseOwnComputer }: { message: string; role?: "status" | "alert"; onRetry?: () => void; onUseOwnComputer?: () => void }) {
  return <div role={role} className="space-y-3">
    <SandboxSaleUnavailable />
    {message && <p className="text-sm text-foreground">{message}</p>}
    {(onUseOwnComputer || onRetry) && <div className="flex flex-wrap gap-2">
      {onUseOwnComputer && <Button onClick={onUseOwnComputer}>Use your own computer instead (free)</Button>}
      {onRetry && <Button variant="outline" onClick={onRetry}>Try again</Button>}
    </div>}
  </div>;
}

/** Every figure the summary and the consent state; any missing one means no sale. */
function completeTerms(terms: GetMachinePricingReadinessResponse): boolean {
  return !!terms.pricingVersion && !!terms.termsSha256 && !!terms.routeId && !!terms.size && terms.monthlyPriceCents > 0n && terms.monthlyPriceCents <= BigInt(Number.MAX_SAFE_INTEGER) && terms.includedOwnSizeHours > 0n && terms.includedDiskGib > 0n && (parseRational(terms.exactHourlyRateCents)?.numerator ?? 0n) > 0n && (parseRational(terms.exactCostWeight)?.numerator ?? 0n) > 0n;
}

function NewSale({ orgId, planId, canManage, terms, children, onRetry, onUseOwnComputer }: { orgId: string; planId: string; canManage: boolean; terms: GetMachinePricingReadinessResponse; children: (monthlyPriceCents?: number) => ReactNode; onRetry: () => void; onUseOwnComputer?: () => void }) {
  const [accepted, setAccepted] = useState(false);
  const complete = completeTerms(terms);
  const holds = terms.holdReasons ?? [];
  const ready = complete && terms.activationReady && terms.activationState === "ready_for_explicit_signup_checkout" && !terms.effectivePeriodStart && holds.length === 0;
  // Never a sentence built from absent figures (": $0.00/month, 0 hours").
  if (!complete && holds.length === 0) return <CheckoutUnavailable message="Machine pricing is unavailable right now." onRetry={onRetry} onUseOwnComputer={onUseOwnComputer} />;
  if (!ready) return <div className="space-y-3">
    <h3 className="text-sm font-semibold">Machine checkout is paused</h3>
    <ul className="list-inside list-disc text-sm text-muted-foreground">{friendlyCheckoutHolds(holds).map(message => <li key={message}>{message}</li>)}</ul>
    <CheckoutUnavailable message={onUseOwnComputer ? "You can still finish setup and run Reliant on your own computer." : ""} onRetry={onRetry} onUseOwnComputer={onUseOwnComputer} />
  </div>;
  const size = formatSizeLabel(terms.size);
  const price = formatPrice(terms.monthlyPriceCents);
  const hours = String(terms.includedOwnSizeHours);
  const overage = exactCentsLabel(terms.exactHourlyRateCents);
  // No consent checkbox (owner, 2026-11-06: it deterred people in the funnel).
  // Agreement is the Continue click, stated under the button. The server-side
  // record is unchanged: payment mounts only after Continue, inside
  // MachineSaleContext, and minting the intent or session sends these exact
  // pricing_version + terms_sha256, which is where the control plane writes
  // the machine signup consent (prepareMachineSignup) and refuses any other
  // terms. Stripe needs no consent flag of its own.
  return <div className="space-y-3">
    <h3 className="text-sm font-semibold">Your machine plan</h3>
    <p className="text-sm" data-testid="machine-sale-summary">{size} · {price}/mo · includes {hours} hours, then {overage}/hr · cancel anytime</p>
    <p className="text-xs text-muted-foreground">Reliant Cloud usage and AI credit are billed separately.</p>
    {!canManage ? <p className="text-sm"><SandboxSaleUnavailable />Only an organization owner or admin can buy a machine plan.</p> : accepted
      ? <MachineSaleContext.Provider value={{ orgId, planId, pricingVersion: terms.pricingVersion, termsSha256: terms.termsSha256 }}>{children(Number(terms.monthlyPriceCents))}</MachineSaleContext.Provider>
      : <div className="space-y-2">
        <Button fullWidth size="lg" onClick={() => setAccepted(true)}>Continue</Button>
        <p className="text-center text-xs text-muted-foreground" data-testid="machine-sale-agreement">
          By continuing you agree to the{" "}
          <a href={TERMS_URL} target="_blank" rel="noopener noreferrer" className="underline underline-offset-2">Terms</a>
          {" "}and the plan&apos;s monthly charge.
        </p>
      </div>}
  </div>;
}
