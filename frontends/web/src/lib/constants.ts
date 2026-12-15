/**
 * Application-wide constants
 * 
 * Centralizes magic numbers and configuration values for easier maintenance
 * and documentation.
 */

import { loadConfig } from "./config_gen";
import { isPackagedRendererOrigin } from "./protocol";
import { onForgeHost } from "./shell";

// ============================================================================
// Environment Detection
// ============================================================================

/**
 * Runtime dev-mode detection.
 *
 * Important: in Electron we must prefer RELIANT_CONFIG.isDev (derived from app.isPackaged)
 * over Vite's build-time import.meta.env.DEV to avoid dev/prod mismatches in packaged builds.
 */
export const getIsDev = (): boolean => {
  if (typeof window !== "undefined") {
    const isElectronRuntime = !!window.electronAPI || !!window.RELIANT_CONFIG?.isElectron;
    if (isElectronRuntime) {
      // Primary source in Electron: RELIANT_CONFIG.isDev (derived from app.isPackaged)
      if (typeof window.RELIANT_CONFIG?.isDev === "boolean") {
        return window.RELIANT_CONFIG.isDev;
      }

      // Fallback during very early bootstrap before RELIANT_CONFIG is injected:
      // - the packaged renderer's own scheme means packaged app => production
      // - http(s) in local Electron dev => allow dev behavior
      if (isPackagedRendererOrigin()) {
        return false;
      }

      return !!import.meta.env.DEV;
    }
  }

  return !!import.meta.env.DEV;
};

/**
 * Runtime Electron detection. True only when running inside the Electron shell
 * (the desktop app); false in the plain-browser (web) build. Use this to gate
 * Electron-only features such as the embedded <webview> browser, which does not
 * exist in web (there, links open in a new tab via window.open instead).
 */
export const isElectron = (): boolean =>
  typeof window !== "undefined" &&
  (!!window.electronAPI || !!window.RELIANT_CONFIG?.isElectron);

/**
 * Backwards-compatible snapshot for existing call sites.
 * Prefer getIsDev() in runtime-sensitive paths (auth, transport, storage).
 */
export const isDev = getIsDev();

/** Hosted app origin used when the runtime config names none. */
const DEFAULT_APP_URL = "https://app.reliantlabs.io";

/**
 * True for an origin that only means something on the machine that produced it.
 * A loopback origin, or the packaged renderer's own scheme, is never a valid
 * public redirect target: handing one to an identity provider sends the user's
 * browser to a port on their own machine that either isn't listening or belongs
 * to an unrelated process — or, for `app://bundle`, to a scheme that exists
 * only inside this Electron process and that no browser can resolve at all.
 */
const isLocalOrigin = (origin: string): boolean => {
  if (!origin || origin === "null") return true;
  try {
    const { protocol, hostname } = new URL(origin);
    // `app:` is the packaged renderer's scheme, `file:` its pre-v1.7.0
    // predecessor. Neither is reachable from outside this process.
    if (protocol === "file:" || protocol === "app:") return true;
    return (
      hostname === "localhost" ||
      hostname === "127.0.0.1" ||
      hostname === "[::1]" ||
      hostname === "::1" ||
      hostname.endsWith(".localhost")
    );
  } catch {
    return true;
  }
};

/**
 * Public origin of the web app — the base for any URL that leaves this process
 * and comes back, such as an OAuth `redirectTo`.
 *
 * In a BROWSER the document origin is always the right answer, and that
 * includes local development: a dev server on `localhost:3000` is a real,
 * registered redirect target that the browser genuinely navigates back to.
 *
 * In the PACKAGED DESKTOP APP it is not. There the renderer is served locally,
 * so its origin is `file://` or an ephemeral loopback port that changes every
 * launch and is registered with no provider. Handing that to an identity
 * provider is what produced the `http://127.0.0.1:61655/auth/callback`
 * redirects seen in the field. Electron finishes OAuth by opening the system
 * browser, so the redirect must name a URL that is reachable from outside this
 * process — the hosted app.
 *
 * Lookup order: the runtime config's APP_URL, then the document origin when
 * it is trustworthy for this runtime, then the hosted default.
 */
export const getAppURL = (): string => {
  // The forge host is served from the SAME bundle and config.js as Reliant,
  // so APP_URL names Reliant's origin there. Its OAuth and magic-link
  // redirects must come back to the forge host, where the PKCE verifier and
  // the per-origin session live, never to app.*. A question about the ORIGIN,
  // not the brand (lib/shell.ts onForgeHost).
  if (typeof window !== "undefined" && onForgeHost() && window.location.origin !== "null") {
    return window.location.origin;
  }

  const configured = loadConfig().APP_URL;
  if (configured.length > 0) {
    return configured.replace(/\/$/, "");
  }

  if (typeof window !== "undefined") {
    const origin = window.location.origin;
    // In a browser the document origin is the app's real address, dev servers
    // included. In Electron it is only usable when it is a remote host — a
    // loopback or file:// origin there is local to the desktop shell and
    // unreachable from the system browser that completes the OAuth round trip.
    const originIsUsable = isElectron() ? !isLocalOrigin(origin) : origin !== "null";
    if (originIsUsable) return origin;
  }

  return DEFAULT_APP_URL;
};

/**
 * URL for the platform-api (control-plane) API.
 *
 * Points at platform-api, which owns endpoints like /api/proxy-session that
 * mint workspace-proxy session tokens.
 *
 * Lookup order: window.RELIANT_CONFIG (Electron-injected) first, then the
 * runtime config's CONTROL_PLANE_API_URL.
 */
export const getControlPlaneURL = (): string | undefined => {
  if (typeof window !== "undefined" && window.RELIANT_CONFIG?.controlPlaneURL) {
    return window.RELIANT_CONFIG.controlPlaneURL;
  }

  const cpURL = loadConfig().CONTROL_PLANE_API_URL;
  return cpURL.length > 0 ? cpURL : undefined;
};

// ============================================================================
// Chat Store Constants
// ============================================================================

/**
 * Maximum number of messages to keep in memory per chat.
 * Beyond this limit, older messages are trimmed to prevent memory bloat.
 * Users can still load older messages via pagination.
 */
export const MAX_MESSAGES_IN_MEMORY = 500;

/**
 * Number of messages to retain when trimming.
 * When MAX_MESSAGES_IN_MEMORY is exceeded, we trim down to this count.
 * The gap (500 - 400 = 100) provides hysteresis to avoid frequent trimming.
 */
export const MESSAGES_TO_KEEP_ON_TRIM = 400;

/**
 * Maximum number of error/info/run events to keep per chat.
 * Prevents memory bloat from long-running chats with many events.
 * Older events are trimmed when this limit is exceeded.
 */
export const MAX_EVENTS_IN_MEMORY = 200;

/**
 * Maximum number of tool call states to keep per chat.
 * Prevents memory bloat from chats with many tool executions.
 */
export const MAX_TOOL_CALL_STATES = 500;

/**
 * Maximum number of processed messages to cache per chat.
 * Should match MAX_MESSAGES_IN_MEMORY to avoid cache growing larger than message list.
 */
export const MAX_PROCESSED_MESSAGES = 500;

/**
 * Maximum number of concurrent gRPC/WebSocket streams per client.
 * Older streams are evicted using LRU when this limit is reached.
 * Balances real-time updates against connection resource usage.
 */
export const MAX_CONCURRENT_STREAMS = 5;

/**
 * Watchdog delay in ms for the streaming delta buffer.
 *
 * Streaming content deltas are coalesced onto an animation frame, so the
 * normal commit cadence is ~16ms and this timer never fires. It exists for
 * the cases where requestAnimationFrame does not: a backgrounded tab throttles
 * frames to a crawl or suspends them entirely, and a non-browser environment
 * has no rAF at all. Without the watchdog a stream would stall invisibly.
 *
 * 250ms is the old newline-buffer timeout, kept as the worst-case latency
 * ceiling it already was.
 */
export const STREAMING_FLUSH_FALLBACK_MS = 250;

// ============================================================================
// gRPC Client Constants
// ============================================================================

/**
 * Default timeout for gRPC requests in milliseconds.
 * Prevents requests from hanging indefinitely.
 * 
 * Note: Browsers limit HTTP/1.1 to ~6 concurrent connections per origin.
 * Short timeouts help prevent connection starvation in local dev.
 */
export const DEFAULT_GRPC_TIMEOUT_MS = 10000;

/**
 * Extended timeout for file operations (read/write large files).
 */
export const FILE_OPERATION_TIMEOUT_MS = 30000;

/**
 * Extended timeout for chat operations that involve workflow initialization.
 */
export const CHAT_OPERATION_TIMEOUT_MS = 30000;

/**
 * Extended timeout for MCP operations (external process startup).
 */
export const MCP_OPERATION_TIMEOUT_MS = 60000;

/**
 * Extended timeout for attachment uploads.
 */
export const UPLOAD_TIMEOUT_MS = 60000;

// Worktree operations timeout - git commands and copied files can exceed 30s on larger repos.
export const WORKTREE_OPERATION_TIMEOUT_MS = 120000;

/**
 * OAuth flows have no fixed timeout — the user can take as long as needed to
 * complete authentication in the browser. Cancellation is handled by the
 * AbortController in the UI hooks (useClaudeOAuth / useCodexOAuth).
 */
export const OAUTH_TIMEOUT_MS = 0;

/**
 * Extended timeout for OAuth token exchange with external providers.
 */
export const OAUTH_EXCHANGE_TIMEOUT_MS = 30000;

/**
 * Extended timeout for provider API key validation (external network call).
 */
export const PROVIDER_VALIDATION_TIMEOUT_MS = 20000;

// ============================================================================
// UI Constants
// ============================================================================

/**
 * Collapsed height threshold for tool execution content (in pixels).
 * Content exceeding this height shows expand/collapse controls.
 */
export const TOOL_CONTENT_COLLAPSED_HEIGHT = 100;

/**
 * Maximum reconnection attempts for streaming connections.
 */
export const MAX_RECONNECT_ATTEMPTS = 10;

/**
 * Base delay for reconnection backoff (in ms).
 * Actual delay uses exponential backoff with jitter.
 */
export const RECONNECT_BASE_DELAY_MS = 1000;

/**
 * Maximum reconnection delay (in ms).
 */
export const RECONNECT_MAX_DELAY_MS = 30000;