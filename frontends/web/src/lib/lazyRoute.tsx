// Copyright (c) 2025 Reliant Labs

/**
 * Code-split route components that survive a deploy.
 *
 * Every screen is its own chunk, named by content hash. A tab opened before a
 * deploy still asks for the previous build's chunks, and once those are gone
 * the static host answers index.html, so the import rejects ("Failed to fetch
 * dynamically imported module"). Reloading is the right recovery: the new
 * index.html names chunks that exist.
 *
 * TanStack's lazyRouteComponent reloads too, but from inside RENDER: every
 * render of the route after the failure calls `window.location.reload()`. The
 * browser runs `beforeunload` listeners synchronously inside that call, so a
 * listener that touches React state schedules a render that renders the route
 * again, which reloads again. That is how opening the Inbox froze the tab in
 * ELECTRON-CC.
 *
 * So the failed import never reaches TanStack. It resolves instead to a stand-in
 * screen that reloads from an effect — once, after it commits, whatever renders
 * follow. Nothing reloads until the screen is actually shown: the mobile shell
 * warms every screen's chunk in the background, and a stale chunk found that
 * way must not reload the page out from under the user. Nor does anything reload
 * during a voice call, which the reload would end (holdReloads).
 *
 * The chunks the first page itself needs (the route tree, a fixture pack) also
 * go through importWithRetry: they load on every visit, so a connection that
 * drops for a moment must not cost the visit.
 */

import { useEffect, useSyncExternalStore } from "react";
import { lazyRouteComponent } from "@tanstack/react-router";
import { DEPLOYED_BUILD_URL } from "./deployedBuild";

const RELOAD_KEY_PREFIX = "reliant:stale-chunk-reload:";

/** How a browser — or Vite's preload helper — rejects a chunk it cannot load. */
export function isChunkLoadError(error: unknown): error is Error {
  if (!(error instanceof Error)) return false;
  const { message } = error;
  return (
    message.startsWith("Failed to fetch dynamically imported module") || // Chromium
    message.startsWith("error loading dynamically imported module") || // Firefox
    message.startsWith("Importing a module script failed") || // Safari
    message.includes("is not a valid JavaScript MIME type") || // Safari, answered index.html
    isStylesheetError(error)
  );
}

/** Vite's __vitePreload: a stylesheet of the chunk did not load. */
function isStylesheetError(error: Error): boolean {
  return error.message.startsWith("Unable to preload CSS");
}

/**
 * A chunk failed again after the reload that should have fixed it. Its message
 * deliberately matches none of the patterns above: TanStack answers those with
 * its own reload-in-render, and this belongs to the route's error boundary.
 */
export class StaleBuildError extends Error {
  constructor(cause: Error) {
    super(
      "This screen couldn't be loaded after retrying. A network, asset or server error may be preventing it from loading.",
      { cause },
    );
    this.name = "StaleBuildError";
  }
}

/** A chunk that did not load, whether or not a reload may still help. */
export function isChunkFailure(error: unknown): error is Error {
  return isChunkLoadError(error) || error instanceof StaleBuildError;
}

/** The waits before each further try of importWithRetry: five seconds in all. */
const RETRY_WAITS_MS = [500, 1_500, 3_000];
const SERVER_CHECK_TIMEOUT_MS = 5_000;

/** Whether the app's own server answers now, so that a reload would find the page. */
async function serverAnswers(): Promise<boolean> {
  try {
    const res = await fetch(`${DEPLOYED_BUILD_URL}?t=${Date.now()}`, {
      cache: "no-store",
      signal: AbortSignal.timeout(SERVER_CHECK_TIMEOUT_MS),
    });
    return res.status < 500;
  } catch {
    return false;
  }
}

/**
 * Import a chunk the first page needs, over a connection that may drop for a
 * moment. Rejects with the import's own error once a reload can help, and with
 * a StaleBuildError while the server cannot be reached: a reload then would only
 * swap the app for the browser's error page. staleChunkModule takes either.
 *
 * Trying again is not enough alone. Until 2026 browsers remembered a failed
 * module for the life of the page and answered the next import() of it, or of a
 * module it imports, without a request. Chrome 156 and Firefox 155 ask again; the
 * older ones, and the Chromium in our desktop app, need the reload.
 */
export async function importWithRetry<T>(importer: () => Promise<T>): Promise<T> {
  let failure: Error;
  try {
    return await importer();
  } catch (error) {
    if (!isChunkLoadError(error)) throw error;
    failure = error;
  }
  for (const wait of RETRY_WAITS_MS) {
    await new Promise((resolve) => setTimeout(resolve, wait));
    // Vite does not ask for a failed stylesheet again: a second import would
    // succeed without it, and the page would come up unstyled.
    if (!isStylesheetError(failure)) {
      try {
        return await importer();
      } catch (error) {
        if (!isChunkLoadError(error)) throw error;
        failure = error;
      }
    }
    if (await serverAnswers()) throw failure;
  }
  throw new StaleBuildError(failure);
}

/** Why the page must not reload by itself now. */
export interface ReloadHold {
  held(): boolean;
  subscribe(onChange: () => void): () => void;
}

let reloadHold: ReloadHold = { held: () => false, subscribe: () => () => {} };

/** Registered by the voice call (Voice/voiceCallStore.ts), which the entry chunk cannot import. */
export function holdReloads(hold: ReloadHold): void {
  reloadHold = hold;
}

/**
 * Claim this page's one reload for a missing chunk. One per chunk per session:
 * the reload loads a new build whose chunks have new names, so the same chunk
 * failing again means reloading does not fix it. Without sessionStorage nothing
 * would bound the reloads, so none is claimed.
 */
function claimReload(error: Error): boolean {
  const key = RELOAD_KEY_PREFIX + error.message;
  try {
    if (sessionStorage.getItem(key) !== null) return false;
    sessionStorage.setItem(key, "1");
    return true;
  } catch {
    return false;
  }
}

function ReloadingScreen() {
  const held = useSyncExternalStore(reloadHold.subscribe, reloadHold.held);
  useEffect(() => {
    if (!held) window.location.reload();
  }, [held]);
  return (
    <div className="flex h-screen items-center justify-center bg-background text-sm text-muted-foreground" role="status">
      {held ? "This screen needs a reload, which would end your call. It reloads after the call." : "Reloading Reliant…"}
    </div>
  );
}

/** The module a route import resolves to when its chunk is gone. */
export function staleChunkModule(error: Error, exportName: PropertyKey) {
  const unreachable = error instanceof StaleBuildError;
  const Screen = !unreachable && claimReload(error)
    ? ReloadingScreen
    : function StaleBuildScreen(): never {
        throw unreachable ? error : new StaleBuildError(error);
      };
  return { [exportName]: Screen };
}

/**
 * lazyRouteComponent, with a stale chunk handled by a screen that reloads from
 * an effect rather than by TanStack's reload during render. Use it for every
 * code-split route component.
 */
export function lazyRoute<T extends Record<string, any>, TKey extends keyof T = "default">(
  importer: () => Promise<T>,
  exportName?: TKey,
) {
  return lazyRouteComponent<T, TKey>(
    () =>
      importer().catch((error: unknown) => {
        if (!isChunkLoadError(error)) throw error;
        return staleChunkModule(error, exportName ?? "default") as unknown as T;
      }),
    exportName,
  );
}
