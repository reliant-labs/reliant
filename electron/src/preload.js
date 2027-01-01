const { contextBridge, ipcRenderer, webFrame } = require('electron');

// Deliver the clipboard value as one operation, never a flag consumed by a
// later paste. The composer cancels this event to insert without conversion;
// native editable fields retain Chromium's input/undo/React event behavior.
ipcRenderer.on('paste-plain-text', (_event, text) => {
  if (typeof text !== 'string' || text === '') return;
  const target = document.activeElement;
  if (!target) return;
  const event = new CustomEvent('reliant:paste-plain-text', {
    bubbles: true,
    cancelable: true,
    detail: { text },
  });
  if (target.dispatchEvent(event)) {
    document.execCommand('insertText', false, text);
  }
});

// Store config in preload context
let reliantConfig = null;

// Menu shortcuts (electron/src/menu-shortcuts.js). Main can deliver one before
// the renderer is listening: a window opened for File › New Tab, or the tray's
// "New Chat", has finished loading its page, but React has not yet mounted the
// hook that subscribes. Sent then, the id would be dropped, and the old fix was
// a guessed delay. Instead this listener exists from the moment the page does,
// and holds ids that arrive with nobody subscribed until someone is.
//
// Held ids expire: one the user asked for while the app was still starting is
// what they want, but one that fires long afterwards — say once they have
// signed in — is a surprise.
const MENU_SHORTCUT_HOLD_MS = 10000;
const MENU_SHORTCUT_HOLD_MAX = 10;
const menuShortcutSubscriptions = new Set();
let heldMenuShortcuts = []; // { shortcutId, at }
let heldFlushScheduled = false;

function runMenuShortcut(shortcutId) {
  for (const { callback } of [...menuShortcutSubscriptions]) {
    try {
      callback(shortcutId);
    } catch (error) {
      console.error('[Preload] menu shortcut handler failed:', shortcutId, error);
    }
  }
}

// Hands held ids to the subscribers a turn after one subscribes: the
// subscriber has its unsubscribe back first, and a subscription that is
// immediately torn down and redone (React StrictMode) gets them once, not twice.
function scheduleHeldMenuShortcuts() {
  if (heldFlushScheduled || heldMenuShortcuts.length === 0) return;
  heldFlushScheduled = true;
  setTimeout(() => {
    heldFlushScheduled = false;
    if (menuShortcutSubscriptions.size === 0) return;
    const now = Date.now();
    const due = heldMenuShortcuts.filter(({ at }) => now - at <= MENU_SHORTCUT_HOLD_MS);
    heldMenuShortcuts = [];
    for (const { shortcutId } of due) {
      runMenuShortcut(shortcutId);
    }
  }, 0);
}

ipcRenderer.on('menu-shortcut', (_event, shortcutId) => {
  if (typeof shortcutId !== 'string' || shortcutId === '') return;
  // While held ids are about to be handed over, queue behind them so the
  // shortcuts still run in the order they were invoked.
  if (menuShortcutSubscriptions.size > 0 && !heldFlushScheduled) {
    runMenuShortcut(shortcutId);
    return;
  }
  heldMenuShortcuts.push({ shortcutId, at: Date.now() });
  heldMenuShortcuts = heldMenuShortcuts.slice(-MENU_SHORTCUT_HOLD_MAX);
});

// An app page a `reliant://open?url=` link asked for (deep-link.js), held the
// same way as a menu shortcut: it can arrive once the page has loaded but
// before the router's listener is mounted. Only the latest is kept, and only
// for a while: a link clicked long ago is not where the person wants to be now.
const OPEN_ROUTE_HOLD_MS = 10000;
const openRouteSubscriptions = new Set();
let heldOpenRoute = null; // { route, at }

ipcRenderer.on('open-route', (_event, route) => {
  if (typeof route !== 'string' || !route.startsWith('/') || route.startsWith('//')) return;
  if (openRouteSubscriptions.size > 0) {
    for (const callback of [...openRouteSubscriptions]) callback(route);
    return;
  }
  heldOpenRoute = { route, at: Date.now() };
});

// The desktop app's versions, for the web runtime's telemetry: it reads
// window.forgeDesktop once at startup and reports them as app.desktop.version,
// app.desktop.electron.version and app.desktop.chromium.version, so the console
// can tell which desktop release a session, trace or error ran on. Only the main
// process knows the app's version (app.getVersion()), so it passes it on the
// command line (window-config.js, DESKTOP_VERSION_ARG); this sandboxed preload
// can read process.argv and process.versions, and nothing else of the app. Each
// value must look like a version or it is left out. Nothing is sent from here:
// the runtime sends only while crash and error reporting is on.
const DESKTOP_VERSION_ARG = '--reliant-app-version=';
const DESKTOP_VERSION_RE = /^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$/;

function desktopVersions() {
  const pick = (v) => (typeof v === 'string' && DESKTOP_VERSION_RE.test(v) ? v : undefined);
  const argv = Array.isArray(process.argv) ? process.argv : [];
  const arg = argv.find((a) => typeof a === 'string' && a.startsWith(DESKTOP_VERSION_ARG));
  const versions = process.versions || {};
  return Object.freeze({
    appVersion: pick(arg ? arg.slice(DESKTOP_VERSION_ARG.length) : undefined),
    electronVersion: pick(versions.electron),
    chromiumVersion: pick(versions.chrome),
  });
}

contextBridge.exposeInMainWorld('forgeDesktop', desktopVersions());

// Expose protected methods that allow the renderer process to use
// the ipcRenderer without exposing the entire object
contextBridge.exposeInMainWorld('electronAPI', {
  // Get the current config
  getConfig: () => reliantConfig,
  getVersion: () => ipcRenderer.invoke('get-version'),
  getInstallInfo: () => ipcRenderer.invoke('install:get-info'),
  markFirstLaunchReported: () => ipcRenderer.invoke('install:mark-first-launch-reported'),
  setTelemetryUser: (userId) => ipcRenderer.invoke('telemetry:set-user', userId),
  getBackendPort: () => ipcRenderer.invoke('get-backend-port'),
  getWebPort: () => ipcRenderer.invoke('get-web-port'),
  getBackendStatus: () => ipcRenderer.invoke('get-backend-status'),
  restartBackend: () => ipcRenderer.invoke('restart-backend'),
  showErrorDialog: (title, content) => ipcRenderer.invoke('show-error-dialog', title, content),
  selectDirectory: () => ipcRenderer.invoke('select-directory'),
  openProjectDirectory: (path) => ipcRenderer.invoke('open-project-directory', path),
  openTerminal: (path) => ipcRenderer.invoke('open-terminal', path),
  openExternal: (url) => ipcRenderer.invoke('open-external', url),

  installCLI: () => ipcRenderer.invoke('install-cli'),
  getCliStatus: () => ipcRenderer.invoke('get-cli-status'),

  // Window management
  getWindowContext: () => ipcRenderer.invoke('get-window-context'),
  openWorktreeWindow: (worktreeData) => ipcRenderer.invoke('open-worktree-window', worktreeData),
  switchWorktree: (worktreeData) => ipcRenderer.invoke('switch-worktree', worktreeData),
  setWindowProject: (projectData) => ipcRenderer.invoke('set-window-project', projectData),
  getAllWindows: () => ipcRenderer.invoke('get-all-windows'),
  focusWindow: (windowId) => ipcRenderer.invoke('focus-window', windowId),
  createNewWindow: () => ipcRenderer.invoke('create-new-window'),
  closeWindowIfNoTabs: (tabCount) => ipcRenderer.invoke('close-window-if-no-tabs', tabCount),

  // Window controls
  minimizeWindow: () => ipcRenderer.invoke('minimize-window'),
  maximizeWindow: () => ipcRenderer.invoke('maximize-window'),
  closeWindow: () => ipcRenderer.invoke('close-window'),
  getFullscreenStatus: () => ipcRenderer.invoke('get-fullscreen-status'),
  // View > Zoom In / Zoom Out: 1 unzoomed, 2 at 200%. Synchronous, so the page
  // can place itself clear of the macOS window buttons, which do not zoom, in
  // the frame it lays out (useWindowZoom).
  getZoomFactor: () => webFrame.getZoomFactor(),
  toggleFullscreen: () => ipcRenderer.invoke('toggle-fullscreen'),

  // Auto-updater
  checkForUpdates: () => ipcRenderer.invoke('check-for-updates'),
  // The updater's current state, for a window that mounts after a check.
  getUpdateStatus: () => ipcRenderer.invoke('get-update-status'),
  downloadUpdate: () => ipcRenderer.invoke('download-update'),
  installUpdate: () => ipcRenderer.invoke('install-update'),
  // The server requires a newer version: check, download and install now
  // (main.js "force-update", update-check.js createForcedUpdate).
  forceUpdate: (minVersion) => ipcRenderer.invoke('force-update', minVersion),

  // Ask whether the daemon is connected RIGHT NOW.
  //
  // Pairs with onDaemonConnected: the event is the fast path for a renderer
  // that is already listening, and this is how a renderer that mounted late
  // (the post-sign-in reload) finds out without waiting for a poll.
  isDaemonConnected: () => ipcRenderer.invoke('daemon:is-connected'),

  // Only the current instance's public registry id; no credential or path.
  getLocalDaemonId: () => ipcRenderer.invoke('daemon:get-local-id'),

  // Fires when the local daemon's gateway stream comes up.
  //
  // Consumers should treat this as a REFETCH TRIGGER, not as data: the daemon
  // becomes listable via ListDaemons at registration, which was measured 1.1s
  // before the connected event. Acting on the event alone would race.
  onDaemonConnected: (callback) => {
    const listener = (_event, payload) => callback(payload);
    ipcRenderer.on('daemon-connected', listener);
    return () => ipcRenderer.removeListener('daemon-connected', listener);
  },

  // Whether the server refuses this computer's sign-in (its token was revoked),
  // now and on every change. Signing out and in again replaces the token.
  isDaemonSignInRefused: () => ipcRenderer.invoke('daemon:is-sign-in-refused'),
  onDaemonSignInRefused: (callback) => {
    const listener = (_event, refused) => callback(refused);
    ipcRenderer.on('daemon-sign-in-refused', listener);
    return () => ipcRenderer.removeListener('daemon-sign-in-refused', listener);
  },

  // Start the RFC 8252 loopback listener and return the redirect_uri the
  // provider should send the code to.
  //
  // This line is the whole desktop OAuth flow. main.js has handled
  // `oauth:start-redirect` and oauth-loopback.js has had the listener, but
  // this exposure was never written — so `window.electronAPI.startOAuthRedirect`
  // was `undefined` in EVERY build, packaged and dev alike. The renderer's
  // `bridge?.startOAuthRedirect` guard then skipped silently (its warn is
  // inside the branch it never entered), fell back to the hosted callback, and
  // `opensExternally()` — reading the same absent key — stayed false, so
  // Electron navigated ITSELF to the provider. navigation-policy.js
  // externalized that to the system browser, the code landed in a browser tab,
  // and the renderer holding the PKCE verifier was stranded on the old route.
  // Sign-in could not complete on the desktop app at all.
  //
  // electron.d.ts declared this `startOAuthRedirect?:` — OPTIONAL, so the
  // compiler could never catch its absence. That is the same trap that made
  // `onOAuthCallback` inert before it (see main.js's handler comment). The
  // declaration is required now, but the type describes this file rather than
  // checking it, so the guard against a third occurrence is still a test.
  //
  // Rejects rather than resolving falsy when the listener cannot start: the
  // renderer's fallback lives in one catch block, and a falsy resolve would
  // route past it (electron.d.ts states this contract).
  // Forge sign-in (AUTH_PROVIDER "forge"; main.js forge-auth:*,
  // forge-auth.js). Sign-in runs in the system browser through forge's
  // sign-in handoff; the session it yields stays in the main process, which
  // proxies the renderer's same-origin /_api/@… calls with it. Nothing here
  // returns a credential: only who signed in. A build with Supabase sign-in
  // answers success: false.
  forgeAuth: {
    signIn: () => ipcRenderer.invoke('forge-auth:sign-in'),
    signOut: () => ipcRenderer.invoke('forge-auth:sign-out'),
    sessionChanged: () => ipcRenderer.invoke('forge-auth:session-changed'),
    onChanged: (callback) => {
      const listener = (_event, payload) => callback(payload);
      ipcRenderer.on('forge-auth:changed', listener);
      return () => ipcRenderer.removeListener('forge-auth:changed', listener);
    },
    // The terminal websocket, relayed by the main process (it holds the
    // socket and the session; frames cross IPC). The renderer passes only
    // the terminal's query string, and its own id for the socket, which every
    // event then carries. frontends/web lib/desktop-terminal-socket.ts.
    terminal: {
      open: (query, id) =>
        ipcRenderer.invoke('forge-auth:terminal-open', String(query || ''), typeof id === 'string' ? id : undefined),
      send: (id, data) => ipcRenderer.send('forge-auth:terminal-send', id, data),
      close: (id, code, reason) => ipcRenderer.invoke('forge-auth:terminal-close', id, code, reason),
      onEvent: (callback) => {
        const listener = (_event, payload) => callback(payload);
        ipcRenderer.on('forge-auth:terminal-event', listener);
        return () => ipcRenderer.removeListener('forge-auth:terminal-event', listener);
      },
    },
  },

  startOAuthRedirect: async () => {
    const result = await ipcRenderer.invoke('oauth:start-redirect');
    if (!result?.success || !result.redirectUri) {
      throw new Error(result?.error || 'OAuth loopback listener failed to start');
    }
    return { redirectUri: result.redirectUri };
  },

  // Provider sign-in (Claude Code / Codex).
  //
  // Two calls, not one, and that split IS the fix. This used to be a single
  // DaemonService/StartOAuthFlow RPC that stayed open across the user's whole
  // browser round trip; it failed at ~15s with "Failed to fetch", and tearing
  // down the request tore down the listener, so the redirect landed on a
  // closed port. Start binds the port and returns immediately; wait spans
  // human time over IPC, where no proxy or gateway can time it out.
  startProviderOAuth: async (authorizeUrlTemplate) => {
    const result = await ipcRenderer.invoke('oauth:provider-login-start', authorizeUrlTemplate);
    if (!result?.success) {
      throw new Error(result?.error || 'Could not start the sign-in listener');
    }
    return { flowId: result.flowId, redirectUri: result.redirectUri };
  },

  waitForProviderOAuth: async (flowId) => {
    const result = await ipcRenderer.invoke('oauth:provider-login-wait', flowId);
    if (!result?.success) {
      throw new Error(result?.error || 'Sign-in did not complete');
    }
    return { code: result.code, state: result.state, redirectUri: result.redirectUri };
  },

  cancelProviderOAuth: (flowId) => ipcRenderer.invoke('oauth:provider-login-cancel', flowId),

  // Integration connection (Slack, Gmail, …): a loopback receiver the API
  // relays the provider's code to. Opens nothing — the renderer starts the
  // flow with the receiver's address, opens the returned authorize URL with
  // openExternal, then collects the code with waitForProviderOAuth.
  startConnectionOAuthReceiver: async () => {
    const result = await ipcRenderer.invoke('oauth:connection-receiver-start');
    if (!result?.success) {
      throw new Error(result?.error || 'Could not start the connection listener');
    }
    return { flowId: result.flowId, redirectUri: result.redirectUri };
  },

  // Stripe checkout, kept inside the app. Resolves with the outcome Stripe
  // reported ('success' / 'cancelled'), or 'dismissed' if the user just closed
  // the window.
  openStripeCheckout: async ({ checkoutUrl, returnUrl }) => {
    const result = await ipcRenderer.invoke('billing:open-checkout', {
      checkoutUrl,
      returnUrl,
    });
    if (!result?.success) {
      throw new Error(result?.error || 'Could not open checkout');
    }
    return { outcome: result.outcome };
  },

  // Auth storage
  authLoad: () => ipcRenderer.invoke('auth:load'),
  authSave: (session) => ipcRenderer.invoke('auth:save', session),
  authClear: () => ipcRenderer.invoke('auth:clear'),

  // Notifications
  showNotification: (options) => ipcRenderer.invoke('show-notification', options),
  getNotificationMuteStatus: () => ipcRenderer.invoke('tray:get-notification-mute-status'),
  setTrayStatus: (status) => ipcRenderer.invoke('tray:set-status', status),
  onNotificationClick: (callback) => {
    const listener = (event, tag) => callback(tag);
    ipcRenderer.on('notification-click', listener);
    // Return cleanup function
    return () => ipcRenderer.removeListener('notification-click', listener);
  },

  // Event listeners
  onNotification: (callback) => {
    ipcRenderer.on('notification', (event, data) => callback(data));
  },
  onWorktreeContextChanged: (callback) => {
    const listener = (event, data) => callback(data);
    ipcRenderer.on('worktree-context-changed', listener);
    return () => ipcRenderer.removeListener('worktree-context-changed', listener);
  },
  onSetWorktreeContext: (callback) => {
    const listener = (event, data) => callback(data);
    ipcRenderer.on('set-worktree-context', listener);
    return () => ipcRenderer.removeListener('set-worktree-context', listener);
  },
  // A shortcut invoked from the application menu or the tray, by id
  // (config/shortcuts.yaml). The renderer runs it through its keystroke
  // dispatcher. Ids that arrived before anyone subscribed are handed to the
  // first subscriber — see the menu-shortcut listener above.
  onMenuShortcut: (callback) => {
    const subscription = { callback };
    menuShortcutSubscriptions.add(subscription);
    scheduleHeldMenuShortcuts();
    return () => menuShortcutSubscriptions.delete(subscription);
  },
  onResumeLastChat: (callback) => {
    const listener = (event) => callback();
    ipcRenderer.on('resume-last-chat', listener);
    return () => ipcRenderer.removeListener('resume-last-chat', listener);
  },
  onTrayGoToChat: (callback) => {
    const listener = (event, payload) => callback(payload || {});
    ipcRenderer.on('tray:go-to-chat', listener);
    return () => ipcRenderer.removeListener('tray:go-to-chat', listener);
  },
  onTrayGoToWorkflowHub: (callback) => {
    const listener = () => callback();
    ipcRenderer.on('tray:go-to-workflow-hub', listener);
    return () => ipcRenderer.removeListener('tray:go-to-workflow-hub', listener);
  },
  onTrayOpenWorkflow: (callback) => {
    const listener = (event, payload) => callback(payload || {});
    ipcRenderer.on('tray:open-workflow', listener);
    return () => ipcRenderer.removeListener('tray:open-workflow', listener);
  },
  onTrayGoToSettings: (callback) => {
    const listener = () => callback();
    ipcRenderer.on('tray:go-to-settings', listener);
    return () => ipcRenderer.removeListener('tray:go-to-settings', listener);
  },
  onTrayAddProject: (callback) => {
    const listener = () => callback();
    ipcRenderer.on('tray:add-project', listener);
    return () => ipcRenderer.removeListener('tray:add-project', listener);
  },
  onTraySwitchWorkspace: (callback) => {
    const listener = (event, payload) => callback(payload || {});
    ipcRenderer.on('tray:switch-workspace', listener);
    return () => ipcRenderer.removeListener('tray:switch-workspace', listener);
  },
  onCloseAllTabs: (callback) => {
    const listener = (event) => callback();
    ipcRenderer.on('close-all-tabs', listener);
    // Return cleanup function
    return () => ipcRenderer.removeListener('close-all-tabs', listener);
  },
  onNavigateTab: (callback) => {
    const listener = (event, direction) => callback(direction);
    ipcRenderer.on('navigate-tab', listener);
    // Return cleanup function
    return () => ipcRenderer.removeListener('navigate-tab', listener);
  },
  onFocusChatSearch: (callback) => {
    const listener = (event) => callback();
    ipcRenderer.on('focus-chat-search', listener);
    // Return cleanup function
    return () => ipcRenderer.removeListener('focus-chat-search', listener);
  },
  onFocusGlobalSearch: (callback) => {
    const listener = (event) => callback();
    ipcRenderer.on('focus-global-search', listener);
    // Return cleanup function
    return () => ipcRenderer.removeListener('focus-global-search', listener);
  },
  onProjectInfo: (callback) => {
    const listener = (event, data) => callback(data);
    ipcRenderer.on('project-info', listener);
    // Return cleanup function
    return () => ipcRenderer.removeListener('project-info', listener);
  },
  onFullscreenChanged: (callback) => {
    const listener = (event, isFullscreen) => callback(isFullscreen);
    ipcRenderer.on('fullscreen-changed', listener);
    // Return cleanup function
    return () => ipcRenderer.removeListener('fullscreen-changed', listener);
  },

  // Keyboard shortcuts — push effective bindings so the native menu's
  // accelerators track the user's remaps instead of silently overriding them.
  // `aliases` (shortcut id → desktop alias chords) is optional: a renderer
  // that predates aliases sends bindings alone.
  updateShortcutBindings: (bindings, aliases) =>
    ipcRenderer.invoke('shortcuts:update', bindings, aliases),

  // The find bar (find-bar.js): shown over this window and focused. The
  // findInPage shortcut decides when; `request` carries the app's theme.
  findInPage: {
    open: (request) => ipcRenderer.invoke('find-bar:open', request),
  },

  // Privacy settings
  updatePrivacySettings: (settings) => ipcRenderer.invoke('update-privacy-settings', settings),
  getPrivacySettings: () => ipcRenderer.invoke('get-privacy-settings'),

  // Analytics

  // Browser API
  browser: {
    createTab: (tabId, url, paneId) => ipcRenderer.invoke('browser:create-tab', tabId, url, paneId),
    closeTab: (tabId) => ipcRenderer.invoke('browser:close-tab', tabId),
    setActiveTab: (tabId) => ipcRenderer.invoke('browser:set-active-tab', tabId),
    navigateTab: (tabId, url) => ipcRenderer.invoke('browser:navigate-tab', tabId, url),
    goBack: (tabId) => ipcRenderer.invoke('browser:go-back', tabId),
    goForward: (tabId) => ipcRenderer.invoke('browser:go-forward', tabId),
    reload: (tabId) => ipcRenderer.invoke('browser:reload', tabId),
    setBounds: (bounds, paneId) => ipcRenderer.invoke('browser:set-bounds', bounds, paneId),
    hideAll: () => ipcRenderer.invoke('browser:hide-all'),
    onTabUpdate: (callback) => {
      const listener = (event, data) => callback(data);
      ipcRenderer.on('browser-tab-update', listener);
      // Return cleanup function
      return () => ipcRenderer.removeListener('browser-tab-update', listener);
    },
  },

  // Platform information
  platform: process.platform,
  // isDevelopment is dynamically set from appInfo.isPackaged after IPC call
  // This static value is a fallback - the real value comes from RELIANT_CONFIG.isDev
  isDevelopment: false,

  // Logging from renderer to main process
  log: (level, ...args) => ipcRenderer.send('log-from-renderer', level, ...args),

  // Listen for backend port updates
  onBackendPort: (callback) => {
    const listener = (event, port) => callback(port);
    ipcRenderer.on('backend-port', listener);
    return () => ipcRenderer.removeListener('backend-port', listener);
  },

  // Open an app page (a chat) a `reliant://open?url=` link named. A page that
  // arrived before anyone subscribed goes to the first subscriber, a turn later.
  onOpenRoute: (callback) => {
    openRouteSubscriptions.add(callback);
    // A turn later, so a subscription torn down and redone at once (React
    // StrictMode) gets it once, by whoever is subscribed then.
    if (heldOpenRoute) {
      setTimeout(() => {
        const held = heldOpenRoute;
        if (!held || openRouteSubscriptions.size === 0) return;
        heldOpenRoute = null;
        if (Date.now() - held.at > OPEN_ROUTE_HOLD_MS) return;
        for (const subscriber of [...openRouteSubscriptions]) subscriber(held.route);
      }, 0);
    }
    return () => openRouteSubscriptions.delete(callback);
  },

  // Listen for open project events
  onOpenProject: (callback) => {
    const listener = (event, projectPath) => callback(projectPath);
    ipcRenderer.on('open-project', listener);
    return () => ipcRenderer.removeListener('open-project', listener);
  },

  // Listen for auto-updater status updates
  onUpdateStatus: (callback) => {
    const listener = (event, status) => callback(status);
    ipcRenderer.on('update-status', listener);
    return () => ipcRenderer.removeListener('update-status', listener);
  },

  // The app menu's "Check for Updates…" found an update: show the update
  // dialog with this status.
  onUpdateReveal: (callback) => {
    const listener = (event, status) => callback(status);
    ipcRenderer.on('update-reveal', listener);
    return () => ipcRenderer.removeListener('update-reveal', listener);
  },


});

// Helper to log to main process
const log = (level, ...args) => {
  ipcRenderer.send('log-from-renderer', level, '[Preload]', ...args);
};

// Inject global configuration for the web app
const injectReliantConfig = async () => {
  log('debug', 'injectReliantConfig called');

  try {
    const [daemonPort, appInfo, backendStatus] = await Promise.all([
      ipcRenderer.invoke('get-backend-port'),
      ipcRenderer.invoke('get-app-info'),
      ipcRenderer.invoke('get-backend-status')
    ]);

    log('debug', 'Daemon status received', { daemonPort, isRunning: backendStatus?.isRunning });

    /**
     * Build the reliantConfig from backend status.
     * The frontend connects to the hosted API URL (not localhost) since
     * the Electron app now runs a local daemon that bridges to the cloud.
     */
    const buildConfig = (status, info) => {
      // apiUrl         = daemon --server URL (platform-api in cloud-dev, the
      //                  build-config-injected hosted endpoint in packaged
      //                  commercial builds). Renderer code that reads
      //                  RELIANT_CONFIG.apiUrl for non-grpc purposes still
      //                  expects this. The `||` is a defensive fallback only —
      //                  status.apiUrl is virtually always set by BackendManager;
      //                  default it to NEUTRAL localhost (not a hosted host) so
      //                  the OSS build ships no Reliant-hosted config.
      // rendererApiUrl = where the renderer's MAIN Connect transport hits for
      //                  reliant.v1.* services (ProjectService, ChatService, …).
      //                  In prod the two collapse; in cloud-dev they're distinct
      //                  processes on different ports. reliantApiBaseUrl() in
      //                  frontends/web/src/lib/connect.ts reads window.RELIANT_CONFIG.grpcUrl.
      const apiUrl = status?.apiUrl || 'http://localhost:8080';
      const rendererApiUrl = status?.rendererApiUrl || apiUrl;
      return {
        grpcUrl: rendererApiUrl,
        apiUrl: apiUrl,
        gatewayUrl: status?.gatewayUrl || '',
        // controlPlaneURL = the platform-api origin (billing, coupons,
        // /api/proxy-session). getControlPlaneURL() in frontends/web/src/lib/constants.ts
        // prefers THIS over the build-time VITE_CONTROL_PLANE_API_URL, so
        // injecting it at runtime lets a config change reach the app without
        // rebuilding the renderer. It was never set, which is why coupons threw
        // "Control plane API URL not configured" in the packaged build.
        controlPlaneURL: status?.controlPlaneUrl || '',
        daemonPort: status?.daemonPort || null,
        isElectron: true,
        platform: info.platform,
        isDev: !info.isPackaged
      };
    };

    // A port means the daemon is starting or up; it need not be connected yet
    if (typeof daemonPort === 'number' && daemonPort > 0) {
      // Store config in preload context
      reliantConfig = buildConfig(backendStatus, appInfo);
      // The status was read when this started, possibly before the port was known.
      reliantConfig.daemonPort = daemonPort;

      // Notify renderer that config is ready via postMessage (works with context isolation)
      window.postMessage({ type: 'reliant-config-ready', config: reliantConfig }, window.location.origin);
      log('info', 'Config ready message posted', { daemonPort });

      // Listen for daemon restart events
      ipcRenderer.on('backend-port', async (event, newPort) => {
        const latestStatus = await ipcRenderer.invoke('get-backend-status');
        reliantConfig = buildConfig(latestStatus, appInfo);
        reliantConfig.daemonPort = newPort;

        // Notify renderer of config change via postMessage
        window.postMessage({ type: 'backend-port-changed', port: newPort }, window.location.origin);
      });
    } else {
      log('debug', 'Daemon not ready yet, waiting for backend-port event', { daemonPort });
      // Daemon not ready, wait for it via event
      ipcRenderer.once('backend-port', async (event, port) => {
        log('debug', 'Received backend-port event', { port });
        if (typeof port === 'number' && port > 0) {
          const [latestAppInfo, latestStatus] = await Promise.all([
            ipcRenderer.invoke('get-app-info'),
            ipcRenderer.invoke('get-backend-status')
          ]);

          reliantConfig = buildConfig(latestStatus, latestAppInfo);
          reliantConfig.daemonPort = port;

          // Notify renderer via postMessage
          window.postMessage({ type: 'reliant-config-ready', config: reliantConfig }, window.location.origin);
          log('info', 'Config ready message posted from backend-port event', { daemonPort: port });
        } else {
          log('error', 'Invalid port received from backend-port event:', port);
        }

        // Set up ongoing listener for daemon restarts
        ipcRenderer.on('backend-port', async (event, newPort) => {
          const latestStatus = await ipcRenderer.invoke('get-backend-status');
          reliantConfig = buildConfig(latestStatus, appInfo);
          reliantConfig.daemonPort = newPort;

          window.dispatchEvent(new CustomEvent('backend-port-changed', {
            detail: { port: newPort }
          }));
        });
      });
    }
  } catch (error) {
    log('error', 'Error in config injection:', error?.message, error?.stack);

    // Still set up listener for backend-port event as fallback
    ipcRenderer.once('backend-port', async (event, port) => {
      log('debug', 'Fallback: received backend-port event', { port });
      const [appInfo, backendStatus] = await Promise.all([
        ipcRenderer.invoke('get-app-info'),
        ipcRenderer.invoke('get-backend-status')
      ]);

      // Defensive fallback only — backendStatus.apiUrl is set by BackendManager.
      // Default to NEUTRAL localhost (not a hosted host) per the OSS-clean
      // contract; the hosted endpoint reaches the renderer via backendStatus.
      const apiUrl = backendStatus?.apiUrl || 'http://localhost:8080';
      const rendererApiUrl = backendStatus?.rendererApiUrl || apiUrl;
      reliantConfig = {
        grpcUrl: rendererApiUrl,
        apiUrl: apiUrl,
        gatewayUrl: backendStatus?.gatewayUrl || '',
        controlPlaneURL: backendStatus?.controlPlaneUrl || '',
        daemonPort: port,
        isElectron: true,
        platform: appInfo.platform,
        isDev: !appInfo.isPackaged
      };

      window.postMessage({ type: 'reliant-config-ready', config: reliantConfig }, window.location.origin);
      log('info', 'Fallback: config ready message posted', { daemonPort: port });
    });
  }
};

// Inject configuration immediately AND when DOM is ready (for reloads)
injectReliantConfig().catch(err => {
  console.error('[Preload] Failed to inject config:', err);
});

window.addEventListener('DOMContentLoaded', () => {
  log('debug', 'DOMContentLoaded event fired, calling injectReliantConfig() again');
  injectReliantConfig().catch(err => {
    console.error('[Preload] Failed to inject config on DOMContentLoaded:', err);
  });
});