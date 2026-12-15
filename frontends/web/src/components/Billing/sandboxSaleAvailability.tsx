import { createContext, useContext, useEffect } from "react";

/**
 * Tells a host page that a sandbox cannot be bought right now.
 *
 * The page that frames a checkout (onboarding's CheckoutStep, "Confirm and
 * pay") cannot see why the purchase stopped: that is decided deep inside
 * MachineSaleConsent (no verified org, pricing unreachable or held, no terms)
 * and in the checkout body (no purchasable plan). Each of those renders
 * {@link SandboxSaleUnavailable}, and the host reads the count to stop
 * promising a payment above a message that says there is none.
 *
 * The value is `report(+1)` on mount and `report(-1)` on unmount, so two
 * notices at once (a paused sale's notice inside its own frame) and a notice
 * that goes away on retry both read right. No provider: nothing reports.
 */
export const SandboxSaleAvailabilityContext = createContext<((delta: 1 | -1) => void) | null>(null);

/** Marks, while mounted, that a sandbox cannot be bought here right now. */
export function SandboxSaleUnavailable(): null {
  const report = useContext(SandboxSaleAvailabilityContext);
  useEffect(() => {
    if (!report) return;
    report(1);
    return () => report(-1);
  }, [report]);
  return null;
}
