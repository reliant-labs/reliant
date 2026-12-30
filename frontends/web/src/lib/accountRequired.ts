import { Code, ConnectError } from "@connectrpc/connect";

import { hasErrorReason } from "./errorReasons";

/**
 * The reason the control plane sets when it refuses something to an account
 * with no email: a managed machine, a compute coupon, publishing, a lasting
 * token. The one thing the owner can do about it is attach an email, so every
 * surface that meets it opens the identity-link modal rather than the plans
 * page (useAccountGate for the first two, api/upgradeInterceptor for the rest).
 */
export const ACCOUNT_REQUIRED_REASON = "account_required" as const;

export const ACCOUNT_REQUIRED_MACHINE_COPY =
  "Add an email to your account to start a sandbox — we use it to reach you about your sandbox and billing.";
export const ACCOUNT_REQUIRED_COUPON_COPY =
  "Add an email to your account to redeem this code — we use it to reach you about your machine and billing.";

/** The rest: the server's own text, shown beneath, says what was refused and whose email is missing. */
export const ACCOUNT_REQUIRED_COPY = "This needs an account with an email address.";

export function isAccountRequiredError(err: unknown): err is ConnectError {
  return (
    err instanceof ConnectError &&
    err.code === Code.FailedPrecondition &&
    hasErrorReason(err, ACCOUNT_REQUIRED_REASON)
  );
}
