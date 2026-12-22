// Capture OAuth credentials before any logger, router or telemetry imports.
import "./lib/oauthCallbackBoot";
// First logging import. Imports are evaluated in order, and this one wraps console
// before any other module can log. A call in the module body instead of an
// import would run AFTER every import below (hoisting), missing all of
// startup — see lib/browser-log-boot.ts.
import "./lib/browser-log-boot";
// A dev fixture preview's page names a control plane (the fixture transport)
// before anything reads the config; a no-op elsewhere and in production builds
// — see fixtures/previewBoot.ts.
import "./fixtures/previewBoot";
// Next, for the same reason: it checks the runtime config (config.js) before
// any module that reads it evaluates, and on a document that cannot work it
// shows what is wrong and stops the boot — see lib/configGuard.ts.
import "./lib/configGuard";
// Then, when CANONICAL_APP_HOST is set, a page load on the forge host is sent
// to it (stopping the boot), before the claim token below leaves the fragment —
// see lib/canonicalHost.ts. Unset, a no-op.
import "./lib/canonicalHostBoot";
// Then a claim link's token leaves the address bar before the router or any
// telemetry SDK can read it — see lib/claimLink.ts.
import "./lib/claimLinkBoot";
// An org invitation link's token, likewise — see lib/inviteLink.ts.
import "./lib/inviteLinkBoot";
// A dev sign-in link's token, likewise; a no-op outside a dev server started
// with VITE_DEV_SIGN_IN=true — see lib/devSignIn.ts.
import "./lib/devSignInBoot";
// Finally the landing site's rid / utm_* handoff is held before the router or a
// sign-in redirect replaces the URL — see lib/landingAttribution.ts.
import "./lib/attributionBoot";
// Hears the browser's one offer to install the app, which it makes before the
// nav that uses it is open — see lib/homeScreenInstall.ts.
import "./lib/homeScreenInstall";

import { createRoot } from "react-dom/client";
// The brand faces, bundled and served from our own origin (index.css names
// them in --font-sans / --font-mono; vite.config.ts preloads the Latin file).
import "@fontsource-variable/geist";
import "@fontsource-variable/geist-mono";
import "./index.css";
import "./components/workflow/workflow-theme.css";
import "./lib/debug.ts";
import "./lib/theme";
import "./lib/tabSwitchProfiler"; // Tab switch performance profiler
import { logger } from "./lib/logger";
import { LoadingSpinner } from "./components/Layout/LoadingSpinner";
import { Root } from "./components/Root";
import { STARTUP_SPINNER_MARKUP } from "./components/icons/StartupSpinnerMark";

import { prefetchMonaco } from "./lib/monacoManager";
import { shouldPreloadMonaco } from "./lib/monacoPreload";
import { waitForConfig, isConfigReady, renderConfigError } from "./lib/configReady";
import { bootFixtures } from "./lib/fixturesBoot";
import { isFixtureMode } from "./lib/fixturesConfig";
import { startChanges } from "./lib/changesStore";
// globalDataStore prefetch is now called from AuthGuard after authentication

// Fixture mode (lib/fixturesConfig.ts): when config.js names a fixture pack,
// its lazy chunk starts loading now and is installed before the first render
// below. Without the key this resolves at once and loads nothing.
const fixtures = bootFixtures();

// The Forge Changes snapshot (lib/changesStore.ts): fetched now, beside the
// boot, so it is in hand before any surface that asks for a change renders.
// It never blocks the render and never rejects.
void startChanges();

// CRITICAL: Wait for Electron's host config BEFORE any gRPC/API calls
// In production Electron builds, RELIANT_CONFIG (the local daemon URL and other
// host facts, not the per-environment runtime config) is injected
// asynchronously by preload.js
// If we don't wait, gRPC clients throw "not ready" errors and auth/settings fail
const configStart = performance.now();
if (!isConfigReady()) {
  logger.info('[Main] ⏳ Waiting for backend configuration (Electron production mode)...');
  
  // Show loading spinner while waiting for config (matches LoadingSpinner component)
  const rootEl = document.getElementById("root");
  if (rootEl) {
    rootEl.innerHTML = `
      <style>
        @keyframes main-spin { to { transform: rotate(360deg); } }
      </style>
      <div style="position: fixed; inset: 0; background: hsl(240 10% 3.9%); display: flex; flex-direction: column;">
        <div style="flex: 1; display: flex; align-items: center; justify-content: center;">
          <div style="position: relative; width: 128px; height: 128px; display: flex; align-items: center; justify-content: center;">
            <svg style="position: absolute; inset: 0; width: 100%; height: 100%; animation: main-spin 1.5s linear infinite;" viewBox="0 0 100 100" aria-hidden="true" focusable="false">
              <defs>
                <linearGradient id="gradient-ring-main" x1="0%" y1="0%" x2="100%" y2="100%">
                  <stop offset="0%" stop-color="#60a5fa" />
                  <stop offset="50%" stop-color="#a78bfa" />
                  <stop offset="100%" stop-color="#60a5fa" stop-opacity="0" />
                </linearGradient>
              </defs>
              <circle cx="50" cy="50" r="45" fill="none" stroke="url(#gradient-ring-main)" stroke-width="2.5" stroke-linecap="round" />
            </svg>
            ${STARTUP_SPINNER_MARKUP}
          </div>
        </div>
      </div>
    `;
  }
  
  try {
    await waitForConfig(15000); // 15 second timeout (backend may need time to start)
    const configDuration = performance.now() - configStart;
    logger.info('[Main] ✅ Backend configuration ready in', configDuration.toFixed(2), 'ms');
  } catch (error) {
    logger.error('[Main] ❌ Backend configuration timeout:', error);
    // Continue anyway - the app will show errors but at least render
    // This allows users to see something and potentially debug
  }
} else {
  logger.info('[Main] ✅ Backend configuration already available (dev mode or reload)');
}

// Warm the editor chunk in the background, after the page has loaded and gone
// idle, so Monaco is ready by the time someone opens a code editor/diff view.
// It is our own lazy chunk (lib/monacoBundle), never part of first paint.
//
// Skipped on the mobile surface and on unauthenticated entry routes such as
// /oauth/consent — see lib/monacoPreload for why each is excluded. Reading the
// pathname rather than the router is deliberate: this runs before React
// mounts, and the predicate is pure.
if (shouldPreloadMonaco(window.location.pathname)) {
  prefetchMonaco();
} else {
  logger.info('[Main] ⏭️  Skipping the Monaco prefetch (no editor on this surface)');
}

// NOTE: Static data prefetch moved to AuthGuard.tsx to run AFTER authentication is ready
// This prevents 401 errors when prefetch runs before auth token is available

// NOTE: StrictMode is intentionally disabled to avoid double-mounting effects
// which causes issues with WebSocket connections and gRPC streams
const root = createRoot(document.getElementById("root")!);

// A fixture page waits for its pack behind the app's own loading screen, not a
// blank one: on a slow connection the pack is seconds away.
if (isFixtureMode()) root.render(<LoadingSpinner escapable={false} />);

// A fixture page that cannot install its pack stops here, naming why, rather
// than rendering the app against backends its document never meant to reach.
try {
  await fixtures;
} catch (error) {
  root.unmount();
  const message = error instanceof Error ? error.message : String(error);
  renderConfigError([`Fixture mode (FIXTURES_SCENARIO) could not start: ${message}`]);
  throw error;
}

root.render(<Root />);
