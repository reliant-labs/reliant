/**
 * Warms the Monaco chunk (`./monacoManager`) in the background, so it is ready
 * by the time someone opens a file or the workflow builder.
 *
 * Monaco is about 1 MB gzipped, more than the whole app entry, so WHEN it
 * starts decides whether it is free. The window's `load` event is too early:
 * it fires when the entry chunks are in, before the route's chunks and the
 * first RPCs are even requested, and Monaco then takes the connection from
 * the page the person is waiting for (measured on a throttled cold load: 3s of
 * the first paint). So it waits for the page itself: the router's first
 * navigation has resolved (its route chunks are in), then nothing has finished
 * loading for QUIET_MS (the page's own data), then an idle period.
 */

import { logger } from "./logger";
import { monacoManager } from "./monacoManager";
import { shouldPreloadMonaco } from "./monacoPreload";

/** No request finished for this long: the page has what it asked for. */
export const QUIET_MS = 2_000;
/** A page that never goes quiet (it polls) is warmed after this long anyway. */
export const MAX_WAIT_MS = 20_000;

/** The one router event this needs, so the module does not import the route tree. */
interface ResolvingRouter {
  subscribe(event: "onResolved", listener: () => void): () => void;
}

/** Calls `done` once no resource has finished loading for QUIET_MS, or after MAX_WAIT_MS. */
function whenNetworkQuiet(done: () => void): void {
  let quiet: ReturnType<typeof setTimeout>;
  const restart = () => {
    clearTimeout(quiet);
    quiet = setTimeout(finish, QUIET_MS);
  };
  const observer = typeof PerformanceObserver === "undefined" ? null : new PerformanceObserver(restart);
  const finish = () => {
    clearTimeout(quiet);
    clearTimeout(deadline);
    observer?.disconnect();
    done();
  };
  const deadline = setTimeout(finish, MAX_WAIT_MS);
  restart();
  observer?.observe({ type: "resource" });
}

function warm(): void {
  if (!shouldPreloadMonaco(window.location.pathname)) {
    logger.info("[MonacoPrefetch] Skipping the Monaco prefetch (no editor on this surface)");
    return;
  }
  monacoManager.getMonaco().catch(() => {
    // Logged by getMonaco; an editor opened later tries again.
  });
}

/** Prefetch Monaco once `router`'s first page is up. An editor opened sooner loads it at once. */
export function prefetchMonacoAfterFirstPage(router: ResolvingRouter): void {
  const unsubscribe = router.subscribe("onResolved", () => {
    unsubscribe();
    whenNetworkQuiet(() => {
      if (typeof window.requestIdleCallback === "function") window.requestIdleCallback(warm, { timeout: 5_000 });
      else warm();
    });
  });
}
