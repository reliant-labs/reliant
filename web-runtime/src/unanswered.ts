// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// The mark on "nothing answers this method". The fixture and mock transports
// answer such a call Unimplemented, which a handler (or a backend) may also
// answer on its own, so theirs carries error metadata saying which it is. A
// caller asks isUnanswered; the message is for people.
//
// Exported from the ./fixture-transport and ./mock-transport subpaths.
import { Code, ConnectError } from "@connectrpc/connect";

/** Error metadata key a fixture or mock transport marks its own errors with. */
export const FIXTURE_ERROR_HEADER = "forge-fixture";

/** {@link FIXTURE_ERROR_HEADER}'s value when nothing answers the method. */
export const FIXTURE_UNANSWERED = "unanswered";

/** The error for a method nothing answers. */
export function unansweredError(message: string): ConnectError {
  return new ConnectError(message, Code.Unimplemented, {
    [FIXTURE_ERROR_HEADER]: FIXTURE_UNANSWERED,
  });
}

/**
 * True when `err` says a fixture or mock transport had nothing to answer the
 * method with: no route, scenario handler, entity fixture or service default.
 * False for an Unimplemented a handler or a backend answered itself, for a
 * `readOnly` refusal, and for anything that is not such an error.
 *
 * Looks through `cause`, so an error an interceptor or the app wrapped still
 * counts. A handler that rethrows the unanswered error of another transport
 * passes the mark on with it.
 */
export function isUnanswered(err: unknown): boolean {
  const seen = new Set<unknown>();
  for (let e = err; e instanceof Error && !seen.has(e); e = e.cause) {
    seen.add(e);
    if (
      e instanceof ConnectError &&
      e.code === Code.Unimplemented &&
      e.metadata.get(FIXTURE_ERROR_HEADER) === FIXTURE_UNANSWERED
    ) {
      return true;
    }
  }
  return false;
}
