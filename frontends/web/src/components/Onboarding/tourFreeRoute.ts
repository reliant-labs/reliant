import { isClaimPath } from "../../lib/claimLink";
import { isAcceptInvitePath } from "../../lib/inviteLink";

/**
 * Pages that own the screen, so no tour opens over them on its own and none is
 * offered there: the dedicated /onboarding route IS the onboarding experience;
 * /claim is someone mid-way through taking over a site; /accept-invite,
 * mid-way through joining an org. A tour the person opened by its URL still
 * shows: this only stops the app volunteering one.
 */
export function isTourFreeRoute(pathname: string): boolean {
  return pathname.startsWith("/onboarding") || isClaimPath(pathname) || isAcceptInvitePath(pathname);
}
