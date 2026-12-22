// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// Version skew: a tab and the backend it calls tell each other which release
// each runs, and the tab recovers when they differ.
//
// ── The problem ──────────────────────────────────────────────────────────
//
// A deploy replaces the backend under every open tab. A tab loaded from
// release N keeps running N's JavaScript for as long as it stays open while
// its calls reach N+1; during a rollout a tab already on N+1 reaches pods
// still on N. A code-split chunk the deploy removed fails to load. Nothing
// told the tab, and only a hard reload fixed it.
//
// ── The handshake (forge/pkg/serverkit release.go is the other half) ────
//
//   request   x-forge-release      the release this tab loaded: the runtime
//             x-forge-release-seq  config's FORGE_RELEASE / FORGE_RELEASE_SEQ,
//                                  which forge renders per deploy
//   response  x-forge-release      the service's release (and its sequence)
//
// The header goes on same-origin calls only by default (Reliant Cloud's
// /_api, a dev proxy): a cross-origin API answers a preflight, and a server
// on a forge that predates the handshake would refuse the header there —
// every call with it. `crossOrigin: true` sends it everywhere once every API
// the app calls runs a forge server that admits it. The response is read
// either way.
//
// ── What the tab does ────────────────────────────────────────────────────
//
// When the service reports a release other than the tab's (and not an older
// one, when both sequences are known — a pod the rollout has not replaced
// yet), the policy (`reload`, the frontend's forge.FrontendSkew) decides:
//
//   prompt      (default) announce it once per release: onUpdateAvailable
//               listeners and a `forge:update-available` window event;
//               RuntimeShell turns it into an "update available" toast.
//               Nothing reloads by itself — a half-filled form survives.
//   navigation  reload on the next client-side route change, so the user
//               lands on the page they asked for, on the new release.
//   off         nothing; the mismatch is only recorded on the rpc span.
//
// A call the service refuses as `client_outdated` (the tab is older than its
// declared floor) always reloads — once per release per tab session
// (sessionStorage), so a stale cached entry document cannot loop it.
//
// ── Chunk-load recovery ──────────────────────────────────────────────────
//
// A dynamic import whose chunk is gone (`vite:preloadError`, webpack's
// ChunkLoadError, the browsers' "Failed to fetch dynamically imported
// module") reloads the page once per release, with the same guard.
//
// Everything here is DOM-free in the type sense (globalThis, guarded), so it
// belongs to the interceptors entry point; under React Native or SSR the
// page-level actions are no-ops.
import { ConnectError } from "@connectrpc/connect";

import { FORGE_ERROR_REASON_HEADER } from "./errors.js";
import { stampCallEntry } from "./interaction-context.js";
import { runtimeConfigValue } from "./runtime-config.js";

import type { Interceptor } from "@connectrpc/connect";

/** The release header, in both directions. */
export const RELEASE_HEADER = "x-forge-release";
/** The release's sequence (a decimal integer, larger is newer). */
export const RELEASE_SEQ_HEADER = "x-forge-release-seq";
/** The reason a service refuses a tab older than its floor with. */
export const CLIENT_OUTDATED_REASON = "client_outdated";
/** The window event an update announcement is also dispatched as. */
export const UPDATE_AVAILABLE_EVENT = "forge:update-available";

/** The runtime config keys the handshake reads (kcl/render.k derives them). */
export const RELEASE_CONFIG_KEYS = {
  release: "FORGE_RELEASE",
  seq: "FORGE_RELEASE_SEQ",
  handshake: "SKEW_HANDSHAKE",
  reload: "SKEW_RELOAD",
  chunkReload: "SKEW_CHUNK_RELOAD",
} as const;

/** sessionStorage keys of the reload-loop guards. */
export const OUTDATED_RELOAD_STORAGE_KEY = "forge.skew.outdated-reload";
export const CHUNK_RELOAD_STORAGE_KEY = "forge.skew.chunk-reload";

/** What a tab does when the service runs another release. */
export type SkewReload = "prompt" | "navigation" | "off";

/**
 * The release handshake's settings. Every field is optional and defaults to
 * the runtime config forge renders for the frontend (FORGE_RELEASE,
 * FORGE_RELEASE_SEQ, SKEW_HANDSHAKE, SKEW_RELOAD, SKEW_CHUNK_RELOAD), so the
 * declaration in KCL is the one place to change it.
 */
export interface ReleaseHandshakeConfig {
  /** The release this tab loaded. Default: FORGE_RELEASE. Empty: none. */
  release?: string;
  /** Its sequence. Default: FORGE_RELEASE_SEQ. */
  seq?: string | number;
  /** Send and read the release at all. Default: SKEW_HANDSHAKE !== "false". */
  handshake?: boolean;
  /** The mismatch policy. Default: SKEW_RELOAD, else "prompt". */
  reload?: SkewReload;
  /** Reload once on a failed chunk load. Default: SKEW_CHUNK_RELOAD !== "false". */
  reloadOnChunkError?: boolean;
  /**
   * Send x-forge-release to cross-origin APIs too. Default false: only once
   * every API the app calls admits the header in its CORS preflight (forge
   * servers do from the release that ships the handshake).
   */
  crossOrigin?: boolean;
  /** Reloads the page. Default: location.reload(). A test seam. */
  reloadPage?: () => void;
}

/** One announcement: the service runs a release this tab did not load. */
export interface UpdateAvailable {
  /** The release this tab runs ("" when it does not know). */
  current: string;
  /** The release the service reported. */
  available: string;
  /**
   * "skew": the service runs another release; "client_outdated": the
   * service refused this tab and a reload was already tried this session.
   */
  reason: "skew" | "client_outdated";
}

type ResolvedHandshake = Required<
  Omit<ReleaseHandshakeConfig, "seq" | "reloadPage">
> & { seq: string; reloadPage: () => void };

const RELOAD_VALUES: readonly SkewReload[] = ["prompt", "navigation", "off"];

/** The settings in force: cfg's, else the runtime config's, else defaults. */
export function resolveReleaseHandshake(
  cfg: ReleaseHandshakeConfig = {},
): ResolvedHandshake {
  const k = RELEASE_CONFIG_KEYS;
  const handshake =
    cfg.handshake ?? runtimeConfigValue(k.handshake) !== "false";
  const configured = runtimeConfigValue(k.reload) as SkewReload | undefined;
  const reload =
    cfg.reload ??
    (configured && RELOAD_VALUES.includes(configured) ? configured : "prompt");
  const seq = cfg.seq ?? runtimeConfigValue(k.seq) ?? "";
  return {
    release: (cfg.release ?? runtimeConfigValue(k.release) ?? "").trim(),
    seq: /^\d+$/.test(String(seq).trim()) ? String(seq).trim() : "",
    handshake,
    reload: handshake ? reload : "off",
    reloadOnChunkError:
      cfg.reloadOnChunkError ?? runtimeConfigValue(k.chunkReload) !== "false",
    crossOrigin: cfg.crossOrigin ?? false,
    reloadPage: cfg.reloadPage ?? defaultReloadPage,
  };
}

function defaultReloadPage(): void {
  const loc = (globalThis as { location?: { reload?: () => void } }).location;
  loc?.reload?.();
}

// ── Announcements ──────────────────────────────────────────────────────────

type UpdateListener = (update: UpdateAvailable) => void;
const listeners = new Set<UpdateListener>();
/** Releases already announced on this page: one prompt per release. */
const announced = new Set<string>();
/** The newest announcement, replayed to a listener that subscribes late. */
let lastAnnounced: UpdateAvailable | null = null;

/**
 * Subscribe to update announcements (see the module header). A listener that
 * subscribes after one was made receives it at once, so a toast host mounted
 * after the first RPC still shows it. Returns the unsubscribe function.
 */
export function onUpdateAvailable(listener: UpdateListener): () => void {
  listeners.add(listener);
  if (lastAnnounced) {
    safely(() => listener(lastAnnounced as UpdateAvailable));
  }
  return () => {
    listeners.delete(listener);
  };
}

function announce(update: UpdateAvailable): void {
  lastAnnounced = update;
  for (const listener of [...listeners]) {
    safely(() => listener(update));
  }
  const target = globalThis as {
    dispatchEvent?: (e: Event) => boolean;
    CustomEvent?: typeof CustomEvent;
  };
  if (
    typeof target.dispatchEvent === "function" &&
    typeof target.CustomEvent === "function"
  ) {
    safely(() =>
      target.dispatchEvent?.(
        new (target.CustomEvent as typeof CustomEvent)(UPDATE_AVAILABLE_EVENT, {
          detail: update,
        }),
      ),
    );
  }
}

function safely(fn: () => unknown): void {
  try {
    fn();
  } catch {
    // An app's listener must never break the call that triggered it.
  }
}

// ── Reload, guarded ────────────────────────────────────────────────────────

function sessionStore(): Storage | null {
  try {
    const s = (globalThis as { sessionStorage?: Storage }).sessionStorage;
    return s ?? null;
  } catch {
    return null; // a sandboxed frame throws on access
  }
}

/**
 * Reload at most once per (guard, release) per tab session. Without
 * sessionStorage it does not reload at all: an unguarded reload could loop.
 */
function reloadOnce(
  key: string,
  release: string,
  reloadPage: () => void,
): boolean {
  const store = sessionStore();
  if (!store) {
    return false;
  }
  const marker = release || "unknown";
  try {
    if (store.getItem(key) === marker) {
      return false;
    }
    store.setItem(key, marker);
  } catch {
    return false;
  }
  reloadPage();
  return true;
}

// ── Reload on the next navigation ──────────────────────────────────────────

let navigationArmed = false;
let navigationUninstall: (() => void) | null = null;

/** Arm a one-shot reload on the next client-side route change. */
function armNavigationReload(reloadPage: () => void): void {
  if (navigationArmed) {
    return;
  }
  const g = globalThis as {
    navigation?: {
      addEventListener(type: string, fn: () => void): void;
      removeEventListener(type: string, fn: () => void): void;
    };
    history?: History;
    location?: { href?: string };
    addEventListener?: (type: string, fn: () => void) => void;
    removeEventListener?: (type: string, fn: () => void) => void;
  };
  const initialURL = g.location?.href;
  const fire = () => {
    if (!navigationArmed || g.location?.href === initialURL) {
      return;
    }
    navigationUninstall?.();
    navigationUninstall = null;
    navigationArmed = false;
    reloadPage();
  };
  if (g.navigation && typeof g.navigation.addEventListener === "function") {
    const nav = g.navigation;
    nav.addEventListener("currententrychange", fire);
    navigationUninstall = () =>
      nav.removeEventListener("currententrychange", fire);
    navigationArmed = true;
    return;
  }
  const history = g.history;
  if (!history || typeof history.pushState !== "function") {
    return;
  }
  const restorers: Array<() => void> = [];
  for (const method of ["pushState", "replaceState"] as const) {
    const original = history[method];
    if (typeof original !== "function") {
      continue;
    }
    const wrapped: History[typeof method] = function (this: History, ...args) {
      const result = original.apply(this, args);
      fire();
      return result;
    };
    history[method] = wrapped;
    restorers.push(() => {
      if (history[method] === wrapped) {
        history[method] = original;
      }
    });
  }
  g.addEventListener?.("popstate", fire);
  navigationUninstall = () => {
    for (const restore of restorers) restore();
    g.removeEventListener?.("popstate", fire);
  };
  navigationArmed = true;
}

// ── Chunk-load recovery ────────────────────────────────────────────────────

const CHUNK_ERROR_PATTERNS = [
  /Loading (CSS )?chunk [\w./-]+ failed/i,
  /Failed to fetch dynamically imported module/i,
  /error loading dynamically imported module/i,
  /Importing a module script failed/i,
  /Unable to preload CSS/i,
];

/**
 * Whether err is a failed code-split chunk load: webpack's / Next.js's
 * ChunkLoadError, or a browser's failed dynamic import.
 */
export function isChunkLoadError(err: unknown): boolean {
  if (err === null || typeof err !== "object") {
    return (
      typeof err === "string" && CHUNK_ERROR_PATTERNS.some((p) => p.test(err))
    );
  }
  const { name, message } = err as { name?: unknown; message?: unknown };
  if (name === "ChunkLoadError") {
    return true;
  }
  return (
    typeof message === "string" &&
    CHUNK_ERROR_PATTERNS.some((p) => p.test(message))
  );
}

let chunkRecoveryUninstall: (() => void) | null = null;

/**
 * Reload the page once per release when a code-split chunk fails to load
 * (see the module header). The policy is read when the failure happens, so
 * installing early is safe. Idempotent: a second call returns the first's
 * uninstall. A no-op without a window to listen on. buildRuntimeInterceptors
 * installs it; an app that builds its own chain calls it from its entry.
 */
export function installChunkRecovery(
  cfg: ReleaseHandshakeConfig = {},
): () => void {
  if (chunkRecoveryUninstall) {
    return chunkRecoveryUninstall;
  }
  const target = globalThis as {
    addEventListener?: (t: string, fn: (e: Event) => void) => void;
    removeEventListener?: (t: string, fn: (e: Event) => void) => void;
  };
  if (
    typeof target.addEventListener !== "function" ||
    typeof target.removeEventListener !== "function"
  ) {
    return () => {};
  }
  const recover = (event: Event | null, err: unknown): void => {
    const r = resolveReleaseHandshake(cfg);
    if (!r.reloadOnChunkError || !isChunkLoadError(err)) {
      return;
    }
    if (reloadOnce(CHUNK_RELOAD_STORAGE_KEY, r.release, r.reloadPage)) {
      // Vite's own default is to throw; the reload replaces it.
      event?.preventDefault();
    }
  };
  const onPreload = (e: Event) =>
    recover(
      e,
      (e as Event & { payload?: unknown }).payload ?? {
        message: "Failed to fetch dynamically imported module",
      },
    );
  const onRejection = (e: Event) =>
    recover(null, (e as Event & { reason?: unknown }).reason);
  const onError = (e: Event) =>
    recover(null, (e as Event & { error?: unknown }).error);
  target.addEventListener("vite:preloadError", onPreload);
  target.addEventListener("unhandledrejection", onRejection);
  target.addEventListener("error", onError);
  chunkRecoveryUninstall = () => {
    target.removeEventListener?.("vite:preloadError", onPreload);
    target.removeEventListener?.("unhandledrejection", onRejection);
    target.removeEventListener?.("error", onError);
    chunkRecoveryUninstall = null;
  };
  return chunkRecoveryUninstall;
}

// ── The interceptor ────────────────────────────────────────────────────────

/** Whether url is on this page's origin (relative URLs are). */
function sameOrigin(url: string): boolean {
  const loc = (globalThis as { location?: { origin?: string; href?: string } })
    .location;
  if (!loc?.href) {
    // No page (SSR, React Native): there is no preflight to fail either way.
    return true;
  }
  try {
    return new URL(url, loc.href).origin === new URL(loc.href).origin;
  } catch {
    return false;
  }
}

function handleServerRelease(
  r: ResolvedHandshake,
  serverRelease: string | null,
  serverSeq: string | null,
): void {
  if (!serverRelease || !r.release || serverRelease === r.release) {
    return;
  }
  // A pod the rollout has not replaced yet is behind this tab, not ahead.
  if (
    r.seq &&
    serverSeq &&
    /^\d+$/.test(serverSeq) &&
    Number(serverSeq) < Number(r.seq)
  ) {
    return;
  }
  if (r.reload === "off" || announced.has(serverRelease)) {
    return;
  }
  announced.add(serverRelease);
  if (r.reload === "navigation") {
    armNavigationReload(r.reloadPage);
    return;
  }
  announce({ current: r.release, available: serverRelease, reason: "skew" });
}

function handleOutdated(
  r: ResolvedHandshake,
  serverRelease: string | null,
): void {
  if (reloadOnce(OUTDATED_RELOAD_STORAGE_KEY, r.release, r.reloadPage)) {
    return;
  }
  // Already reloaded once from this release and still refused: say so
  // instead of looping.
  announce({
    current: r.release,
    available: serverRelease ?? "",
    reason: "client_outdated",
  });
}

/**
 * releaseInterceptor is the browser half of the release handshake (see the
 * module header). buildRuntimeInterceptors puts it directly inside
 * error-normalize, so it sees the service's raw error metadata and every
 * stage after it — the rpc span included — sees the header it set.
 */
export function releaseInterceptor(
  cfg: ReleaseHandshakeConfig = {},
): Interceptor {
  let resolved: ResolvedHandshake | null = null;
  return (next) => async (req) => {
    stampCallEntry(req.header);
    // Resolved on the first call, not at construction: the chain is built
    // when the app's connect module loads, which can be before config.js.
    const r = (resolved ??= resolveReleaseHandshake(cfg));
    if (!r.handshake) {
      return next(req);
    }
    if (r.release && (r.crossOrigin || sameOrigin(req.url))) {
      req.header.set(RELEASE_HEADER, r.release);
      if (r.seq) {
        req.header.set(RELEASE_SEQ_HEADER, r.seq);
      }
    }
    const handleError = (err: unknown) => {
      if (err instanceof ConnectError) {
        const serverRelease = err.metadata.get(RELEASE_HEADER);
        if (
          err.metadata.get(FORGE_ERROR_REASON_HEADER) === CLIENT_OUTDATED_REASON
        ) {
          safely(() => handleOutdated(r, serverRelease));
        } else {
          safely(() =>
            handleServerRelease(
              r,
              serverRelease,
              err.metadata.get(RELEASE_SEQ_HEADER),
            ),
          );
        }
      }
    };
    try {
      const res = await next(req);
      safely(() =>
        handleServerRelease(
          r,
          res.header?.get(RELEASE_HEADER) ?? null,
          res.header?.get(RELEASE_SEQ_HEADER) ?? null,
        ),
      );
      if (res.stream) {
        const messages = res.message;
        return {
          ...res,
          message: (async function* () {
            try {
              yield* messages;
            } catch (err) {
              handleError(err);
              throw err;
            }
          })(),
        };
      }
      return res;
    } catch (err) {
      handleError(err);
      throw err;
    }
  };
}

/** Clears the page-level state. For tests only. */
export function resetReleaseHandshakeForTest(): void {
  listeners.clear();
  announced.clear();
  lastAnnounced = null;
  navigationUninstall?.();
  navigationUninstall = null;
  navigationArmed = false;
  chunkRecoveryUninstall?.();
  chunkRecoveryUninstall = null;
}
