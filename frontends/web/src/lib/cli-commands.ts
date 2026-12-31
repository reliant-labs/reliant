/**
 * Builds copy-pasteable CLI commands with the correct environment variables
 * for the current deployment.
 *
 * In production the `reliant` CLI binary is built with the right server,
 * gateway, admin, and auth defaults compiled in (the proto defaults in
 * proto/reliant/config/v1, and the release's internal/config.BuildDefaults stamp), so we
 * return a bare command. In non-prod — local dev,
 * OSS self-hosted — the user needs explicit env-var overrides so the daemon
 * dials the same hosts the web frontend is using.
 */

import { loadConfig } from "./config_gen";

// ---------------------------------------------------------------------------
// Environment detection
// ---------------------------------------------------------------------------

/** The API origin this deployment's runtime config names. */
function getServerURL(): string {
  return loadConfig().API_URL;
}

/**
 * The daemon-gateway URL, which is a DIFFERENT process from the api-server:
 * ToolsDaemonService (the daemon's bidi stream) is hosted only by the gateway
 * (internal/grpc/server.go), so a daemon pointed at the api-server gets a 404
 * on connect.
 *
 * Runtime wins over build time. Electron's preload publishes the gateway URL
 * BackendManager actually spawned its daemon with, which is authoritative and
 * tracks dynamically-allocated dev ports; the runtime config's GATEWAY_URL is
 * per environment, not per launch. In the browser only the config value exists.
 */
function getGatewayURL(): string {
  if (typeof window !== "undefined" && window.RELIANT_CONFIG?.gatewayUrl) {
    return window.RELIANT_CONFIG.gatewayUrl;
  }
  return loadConfig().GATEWAY_URL;
}

/**
 * True for hosts where the daemon CANNOT work out the gateway on its own.
 *
 * The daemon derives its gateway from the server URL when none is given. For a
 * cloud host that derivation is correct (api.example.com -> gateway.example.com),
 * but for loopback it deliberately declines to guess a port and returns the
 * server URL unchanged (deriveGatewayURL, cmd/reliant/cmd/connection.go).
 * So on localhost an omitted gateway is not "the daemon will figure it out",
 * it is a command that always fails.
 */
function needsExplicitGateway(server: string): boolean {
  if (!server) return false;
  try {
    const { hostname } = new URL(server);
    return hostname === "localhost" || hostname === "127.0.0.1" || hostname === "::1";
  } catch {
    return false;
  }
}

/** Stand-in emitted when a gateway is required but not known at render time. */
export const GATEWAY_URL_PLACEHOLDER = "<your-daemon-gateway-url>";

/**
 * True when the daemon needs explicit env-var overrides to dial the same
 * backend the web frontend uses.
 *
 * CLI_DEFAULTS_BAKED IS THE ONLY INPUT, and it comes from exactly one place:
 * the runtime config control-plane's KCL renders for this frontend, which sets
 * it for prod and withholds it from every other environment. It means the
 * `reliant` binary shipped alongside this build was compiled with matching
 * server / gateway / auth defaults baked in (internal/config.BuildDefaults, via
 * -X ldflags), so the command needs no overrides.
 *
 * Everything without the flag — OSS self-hosted builds, a local dev stack —
 * is non-managed and gets explicit overrides so the daemon dials the right
 * hosts. No hosted hostname is hardcoded here.
 *
 * DO NOT ADD A SECOND CONDITION. This used to short-circuit on
 * `import.meta.env.DEV` before reading the flag, which made Vite's dev/prod
 * mode a competing authority over KCL's. `forge env up prod --target
 * reliant-web` serves the PROD KCL env through `npm run dev`, so that surface
 * rendered prod's hostnames and prod's publishable key behind five
 * RELIANT_*= overrides — for a binary that already knew all of them. Whether
 * the CLI is baked is a fact about the RELEASE, which only KCL knows; it is
 * not observable from the renderer's build mode.
 */
function isNonProd(): boolean {
  return loadConfig().CLI_DEFAULTS_BAKED !== "true";
}

// ---------------------------------------------------------------------------
// Env-var prefix builder
// ---------------------------------------------------------------------------

/**
 * Returns a shell env-var prefix the user can paste verbatim in front of
 * `reliant daemon start`, e.g.:
 *   RELIANT_SERVER_URL=… RELIANT_GATEWAY_URL=…
 *
 * Returns "" when the CLI's defaults are baked (see isNonProd).
 *
 * THESE ARE THE ONLY TWO VARIABLES THE DAEMON READS:
 *
 *   RELIANT_SERVER_URL   ← API_URL
 *   RELIANT_GATEWAY_URL  ← RELIANT_CONFIG.gatewayUrl || GATEWAY_URL
 *
 * both via cmd/reliant/cmd/connection.go, and they are the same two
 * electron/src/backend-manager.js puts in the daemon's environment when it
 * spawns one itself.
 *
 * Three variables used to be emitted here and are deliberately gone. Putting a
 * variable in a copy-pasteable command asserts that it matters; when it does
 * not, the reader has no way to tell, and it spreads:
 *
 *   RELIANT_API_BASE_URL  the managed-LLM proxy origin, read only by
 *                         ResolveReliantBaseURL — whose callers all sit in the
 *                         api-server and the temporal worker, never the
 *                         daemon. Cloud envs get it from KCL on those
 *                         workloads (deploy/kcl/lib/env.k).
 *   RELIANT_AUTH_URL      OAuth provider config, read by internal/auth/oauth.go
 *   RELIANT_AUTH_KEY      for the interactive login flow. `daemon start
 *                         --token` takes a PAT on stdin and never runs it.
 *
 * Only keys with a populated value are emitted.
 */
function envPrefix(): string {
  if (!isNonProd()) return "";

  const parts: string[] = [];

  const server = getServerURL();
  if (server) {
    parts.push(`RELIANT_SERVER_URL=${server}`);
  }

  // Emit the gateway whenever we know it, and emit a visible placeholder when
  // the daemon can't derive it. Silently dropping the line is the one option
  // that produces a copy-pasteable command that cannot work.
  const gateway = getGatewayURL();
  if (gateway) {
    parts.push(`RELIANT_GATEWAY_URL=${gateway}`);
  } else if (needsExplicitGateway(server)) {
    parts.push(`RELIANT_GATEWAY_URL=${GATEWAY_URL_PLACEHOLDER}`);
  }

  return parts.length > 0 ? parts.join(" ") + " " : "";
}

// ---------------------------------------------------------------------------
// Public API
// ---------------------------------------------------------------------------

/**
 * `reliant daemon start` with env overrides when needed. With no stored
 * credential it pairs the machine: it prints a code the person approves in the
 * app (components/Machines/PairMachinePanel), so nothing is pasted into it.
 */
export function daemonStartCommand(): string {
  return `${envPrefix()}reliant daemon start`;
}

/**
 * `reliant auth logout` for the server this deployment uses. The CLI keeps
 * one sign-in per server and logs out of the one it resolves, so outside a
 * baked build the command names RELIANT_SERVER_URL — a bare one would sign
 * out of the build's default server and leave this one's sign-in in place.
 */
export function authLogoutCommand(): string {
  const server = isNonProd() ? getServerURL() : "";
  return server
    ? `RELIANT_SERVER_URL=${server} reliant auth logout`
    : "reliant auth logout";
}

/**
 * True when the rendered command still contains a placeholder the user must
 * replace by hand. The UI should say so rather than presenting the command as
 * ready to paste.
 */
export function daemonStartCommandNeedsEditing(): boolean {
  return daemonStartCommand().includes(GATEWAY_URL_PLACEHOLDER);
}

/**
 * `reliant auth serve` — the localhost OAuth bridge.
 *
 * The server itself contacts no backend: it binds a loopback port, opens the
 * browser, catches the redirect, and hands the code back to the tab that asked
 * (cmd/reliant/cmd/auth_serve.go). The token exchange happens over the
 * BROWSER's authenticated connection, not here.
 *
 * ── Why it still carries an env prefix in dev ─────────────────────────
 *
 * The binary defaults to PRODUCTION (RELIANT_SERVER_URL's default is
 * https://api.reliantapi.com). A dev web app talking to a dev backend must say
 * so explicitly, and the only correct way to do that is on the command line —
 * which means the UI has to SHOW those variables rather than print a bare
 * command that silently resolves to prod.
 *
 * `RELIANT_WEB_ORIGIN` is specific to this command: the helper CORS-checks its
 * caller against an allowlist, and a dev server on a per-worktree port is not
 * in the built-in list. Without it the browser's request is rejected as
 * "origin not allowed".
 *
 * In a production build this returns the bare command, because the compiled
 * defaults are already correct.
 */
export function authServeCommand(): string {
  if (!isNonProd()) return "reliant auth serve";

  const parts: string[] = [];

  // The web app's own origin, so the helper's CORS allowlist accepts it. Read
  // from the live location rather than a build constant: the dev port is
  // allocated per worktree (by the dev stack) and is not knowable at build time.
  if (typeof window !== "undefined" && window.location?.origin) {
    parts.push(`RELIANT_WEB_ORIGIN=${window.location.origin}`);
  }

  return parts.length > 0
    ? `${parts.join(" ")} reliant auth serve`
    : "reliant auth serve";
}

/**
 * Homebrew cask that installs the Reliant desktop app. The desktop app
 * ships the `reliant` CLI and installs it on PATH on first launch — there
 * is no separate CLI-only Homebrew formula.
 */
export const HOMEBREW_CASK_INSTALL =
  "brew install --cask reliant-labs/reliant/reliant";
