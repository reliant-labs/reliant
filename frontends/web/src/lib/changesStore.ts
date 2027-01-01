/**
 * Forge Changes in the web app: the environment's snapshot, loaded once per
 * page load. What each change can be is declared in `changes.yaml` at the repo
 * root, and `forge generate` writes one typed accessor per change into
 * lib/changes_gen.ts (forge docs/changes.md). Who gets which variant is the
 * control plane's, set per environment in the console (Analytics ›
 * Experiments); nothing in this repo launches or ramps a change. A change only
 * decides what a page shows: it is not access control, and the server must
 * never rely on it.
 *
 * startChanges() runs once at boot (main.tsx). Surfaces ask through
 * useChange() (hooks/useChange.ts), which waits for that bounded load and for
 * the org before first exposure, then keeps the answer so a treatment never
 * switches under the person. changesStore() is null until the load settles.
 *
 * An account-unit change can be previewed or rolled out by percentage. An
 * experiment on one can only be measured by a goal event the web app records
 * (trackEvent), which carries the org. The backend's (message_sent,
 * user_first_message, ...) carry none, so it cannot be read by those.
 *
 * The snapshot is `/_forge/changes.json` on the page's own origin, which the
 * platform serves for a hosted static site (app.reliantlabs.io and the custom
 * domains bound to it). The desktop renderer asks its own origin too
 * (app://bundle), where the main process answers with the file from the web app
 * this build belongs to (electron/src/changes-snapshot.js). Missing (a dev
 * server, a self-hosted build, an older desktop app), slow or malformed, it is
 * an empty store: every change is its default.
 */

import { loadChanges, type ChangeEvalContext, type ChangesStore } from "@reliantlabs/forge-web-runtime";

import type { AuthIdentity } from "@/lib/auth/identity";

/** How long the snapshot may take before the page settles on every default. */
export const CHANGES_LOAD_TIMEOUT_MS = 3000;

let store: ChangesStore | null = null;
let loading: Promise<ChangesStore | null> | null = null;

/** Bound both the request and body read; retain any caller cancellation. */
export const timedFetch: typeof fetch = async (input, init) => {
  const controller = new AbortController();
  const signal = init?.signal ?? (input instanceof Request ? input.signal : null);
  const abort = () => controller.abort(signal?.reason);
  if (signal?.aborted) abort();
  else signal?.addEventListener("abort", abort, { once: true });
  const timer = setTimeout(() => controller.abort(), CHANGES_LOAD_TIMEOUT_MS);
  try {
    const response = await fetch(input, { ...init, signal: controller.signal });
    // loadChanges reads text, so include that read in the timeout as well.
    const body = await response.text();
    return new Response(body, { status: response.status, statusText: response.statusText, headers: response.headers });
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener("abort", abort);
  }
};

/** Load the snapshot, once per page. Never rejects (loadChanges's contract). */
export function startChanges(): Promise<ChangesStore | null> {
  if (loading) return loading;
  if (store) return Promise.resolve(store);
  loading = loadChanges({ fetch: timedFetch }).then((loaded) => {
    store = loaded;
    return loaded;
  });
  return loading;
}

/** The loaded store, or null while it loads. */
export function changesStore(): ChangesStore | null {
  return store;
}

/** Whether this session is a person changes are decided for: not a guest, not an API key. */
export function isMeasuredPerson(identity: AuthIdentity | null): identity is AuthIdentity {
  return !!identity && !identity.isAnonymous && !identity.isApiKey;
}

/**
 * The evaluation context. `targetingKey` is the unit `user`: the signed-in
 * person's id, the same id telemetry carries as the user (lib/telemetry.ts),
 * which is what the readout counts a unit by. `account` is the unit `account`:
 * the id of the org the tab acts in (hooks/useChange.ts), left out when there
 * is none. A guest or an API-key session is not a person we measure: no unit,
 * so it gets the default and is never enrolled.
 */
export function changeContext(identity: AuthIdentity | null, account: string | null): ChangeEvalContext {
  if (!isMeasuredPerson(identity)) return {};
  return account ? { targetingKey: identity.id, attributes: { account } } : { targetingKey: identity.id };
}

/** Tests: set the loaded store (null: not loaded), and forget any load. */
export function setChangesStoreForTests(next: ChangesStore | null): void {
  store = next;
  loading = null;
}
