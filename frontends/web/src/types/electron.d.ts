import type { FindBarAPI, FindBarOpenRequest } from "../findBar/protocol";

export interface BackendStatus {
  isRunning: boolean;
  port: number;
  pid: number | null;
  restartAttempts: number;
}

export interface UpdateStatus {
  /**
   * 'forced': the server requires a newer version and the forced update has
   * started but not found one yet (electron/src/update-check.js).
   */
  type: 'checking' | 'available' | 'not-available' | 'downloaded' | 'download-progress' | 'error' | 'forced';
  version?: string;
  /** The update is required, not optional: the dialog cannot be dismissed. */
  forced?: boolean;
  /** With `forced`: the oldest version the server serves. */
  minVersion?: string;
  progress?: {
    percent: number;
    transferred: number;
    total: number;
    bytesPerSecond: number;
  };
  error?: string;
  releaseNotes?: string;
  /**
   * Set when the platform asked this app's daemon to upgrade and the app is
   * fetching the update for it (electron/src/update-check.js
   * createDaemonUpgradeResponder): the dialog opens when it is downloaded,
   * and still waits for the user to restart. Absent from a desktop build
   * that predates it.
   */
  daemonUpgrade?: DaemonUpgradeRequest;
}

/**
 * The platform's request that the daemon upgrade, as the daemon printed it
 * (electron/src/daemon-contract.js parseDaemonUpgradeNotice).
 */
export interface DaemonUpgradeRequest {
  targetVersion: string;
  /** 'routine' | 'normal' | 'security' | 'emergency'. */
  urgency: string;
  /** When the platform wants the upgrade by, unix ms; 0 for none. */
  deadlineUnixMs: number;
  reason: string;
  rolloutId?: string;
  upgradeUrl?: string;
}

export interface NotificationData {
  type: 'info' | 'warning' | 'error';
  message: string;
}

export interface InstallInfo {
  installId: string;
  installedAt: string;
  /** True until the install's app_first_launch event has been delivered. */
  firstLaunchPending: boolean;
  platform: string;
  arch: string;
  version: string;
}

export interface ElectronAPI {
  getConfig: () => ReliantConfig | null;
  getVersion: () => Promise<string>;
  getInstallInfo: () => Promise<InstallInfo>;
  markFirstLaunchReported: () => Promise<void>;
  setTelemetryUser: (userId: string | null) => Promise<void>;
  getBackendPort: () => Promise<number>;
  getWebPort: () => Promise<number>;
  getBackendStatus: () => Promise<BackendStatus>;
  restartBackend: () => Promise<{ success: boolean; error?: string }>;
  showErrorDialog: (title: string, content: string) => Promise<void>;
  selectDirectory: () => Promise<string | null>;
  // The registry id of the daemon this desktop app runs (its `daemon-id`
  // file), read fresh for the current account/server, or null while it has
  // none. Optional: a desktop build that does not
  // expose it leaves the renderer unable to tell which machine is this
  // computer, and lib/localMachine.ts then never offers the native folder
  // dialog for a machine (it could be another computer's folder).
  getLocalDaemonId?: () => Promise<string | null>;
  // Whether the server refuses this computer's sign-in, now and on every
  // change. Optional: an older desktop build does not say.
  isDaemonSignInRefused?: () => Promise<boolean>;
  onDaemonSignInRefused?: (callback: (refused: boolean) => void) => () => void;
  openProjectDirectory: (path: string) => Promise<{ success: boolean; error?: string }>;
  openTerminal: (path: string) => Promise<{ success: boolean; error?: string }>;
  openExternal: (url: string) => Promise<void>;
  installCLI: () => Promise<{ success: boolean; error?: string; message?: string }>;
  getCliStatus: () => Promise<{ installed: boolean; path: string | null; embeddedPath: string | null }>;
  showNotification: (options: any) => Promise<{ success: boolean; muted?: boolean; error?: string }>;
  getNotificationMuteStatus: () => Promise<{ muted: boolean; mutedUntil: number | null; preset: 'unmuted' | 'one_hour' | 'until_tomorrow' | 'custom' }>;
  setTrayStatus: (status: { agentStatus: 'idle' | 'running' | 'error'; activeWorkflows: number; hasChats: boolean; canCreateChat: boolean; currentProjectName: string | null; currentWorktreeName: string | null; currentWorktreeId: string; activeChatId: string | null; activeChatTitle: string | null; recentChats: Array<{ id: string; title: string; activity: string; needsRecovery: boolean }>; workspaces: Array<{ id: string; name: string; isMain: boolean }>; workflows: Array<{ name: string; source: 'builtin' | 'user' | 'project' }>; lastActivityAt: string | null }) => Promise<{ success: boolean; error?: string }>;
  onNotification: (callback: (data: NotificationData) => void) => void;

  // Window management
  getWindowContext: () => Promise<{ worktreeId?: string; projectId?: string; projectName?: string } | null>;
  openWorktreeWindow: (worktreeData: { id: string; name?: string; path?: string; projectId?: string }) => Promise<{ success: boolean; windowId?: string; error?: string }>;
  switchWorktree: (worktreeData: { id: string; name?: string; path?: string; projectId?: string }) => Promise<{ success: boolean; error?: string }>;
  setWindowProject: (projectData: { projectPath: string; projectName?: string; projectId?: string }) => Promise<{ success: boolean; error?: string }>;
  getAllWindows: () => Promise<{ id: string; worktreeId?: string; projectId?: string }[]>;
  focusWindow: (windowId: string) => Promise<{ success: boolean; error?: string }>;
  createNewWindow: () => Promise<{ success: boolean; windowId?: string; error?: string }>;
  closeWindowIfNoTabs: (tabCount: number) => Promise<{ success: boolean; error?: string }>;

  // Window controls
  minimizeWindow: () => Promise<{ success: boolean; error?: string }>;
  maximizeWindow: () => Promise<{ success: boolean; error?: string }>;
  closeWindow: () => Promise<{ success: boolean; error?: string }>;
  getFullscreenStatus: () => Promise<boolean>;
  /** The page's zoom (View › Zoom In / Zoom Out): 1 unzoomed. Absent in an older desktop app. */
  getZoomFactor?: () => number;
  toggleFullscreen: () => Promise<{ success: boolean; isFullScreen?: boolean; error?: string }>;

  // Auto-updater
  /**
   * `status` is the updater's state once the check answers ("available",
   * "not-available", or a download already in flight or done, which a check
   * does not interrupt).
   */
  checkForUpdates: () => Promise<{
    success?: boolean;
    error?: string;
    updateAvailable?: boolean;
    updateInfo?: { version?: string; releaseNotes?: unknown } | null;
    status?: UpdateStatus | null;
  }>;
  downloadUpdate: () => Promise<{ success?: boolean; error?: string }>;
  installUpdate: () => Promise<{ success?: boolean; error?: string }>;
  /**
   * The server requires a newer version: check, download and install without
   * waiting for the user. Absent in a desktop build from before it existed.
   */
  forceUpdate?: (minVersion: string) => Promise<{
    outcome: 'installing' | 'up-to-date' | 'inactive' | 'error';
    error?: string;
  }>;
  onUpdateStatus: (callback: (status: UpdateStatus) => void) => () => void;
  /** The updater's current state, null before any check has answered. */
  getUpdateStatus?: () => Promise<UpdateStatus | null>;
  /** The app menu's "Check for Updates…" asks this window to show the update dialog. */
  onUpdateReveal?: (callback: (status: UpdateStatus | null) => void) => () => void;

  // Event listeners
  onWorktreeContextChanged: (callback: (data: { worktreeId?: string; projectId?: string }) => void) => () => void;
  onSetWorktreeContext: (callback: (data: { worktreeId?: string; projectId?: string }) => void) => () => void;
  /**
   * The native menu (and tray/dock) delivering a keyboard shortcut, by its id
   * in config/shortcuts.yaml. One channel for every shortcut menu item; the
   * keyboard host runs it through the same dispatcher a keystroke uses.
   */
  onMenuShortcut: (callback: (shortcutId: string) => void) => () => void;
  onResumeLastChat: (callback: () => void) => void;
  onTrayGoToChat: (callback: (payload: { chatId?: string }) => void) => void;
  onTrayGoToWorkflowHub: (callback: () => void) => void;
  onTrayOpenWorkflow: (callback: (payload: { workflowName?: string }) => void) => void;
  onTrayGoToSettings: (callback: () => void) => void;
  onTrayAddProject: (callback: () => void) => void;
  onTraySwitchWorkspace: (callback: (payload: { workspaceId?: string }) => void) => void;
  onCloseAllTabs: (callback: () => void) => void;
  onNavigateTab: (callback: (direction: 'next' | 'previous') => void) => void;
  onFocusChatSearch: (callback: () => void) => void;
  onFocusGlobalSearch: (callback: () => void) => void;
  onProjectInfo: (callback: (data: { id?: string; name?: string; path?: string }) => void) => void;
  onFullscreenChanged: (callback: (isFullscreen: boolean) => void) => () => void;
  onOpenProject: (callback: (projectPath: string) => void) => () => void;
  /** An app page (a chat) a `reliant://open?url=` link named; absent before the desktop release that added it. */
  onOpenRoute?: (callback: (route: string) => void) => () => void;

  // OAuth
  //
  // Starts the loopback receiver and returns the redirect URI to hand the
  // provider (RFC 8252). Its PRESENCE is also how web/src/lib/oauth-signin.ts
  // decides to open consent in the system browser instead of navigating this
  // window — Google refuses OAuth in an embedded webview.
  //
  // Rejects (never resolves falsy) when the listener cannot start; the
  // renderer then falls back to the hosted /auth/callback, on one code path.
  //
  // Optional, like every bridge the web bundle needs from the preload: the
  // desktop app loads this bundle from the server, so it can be newer than the
  // preload. A missing bridge means the desktop build is too old, and callers
  // throw DesktopUpdateRequiredError (lib/desktopUpdate.ts) instead of crashing.
  //
  // The code comes back by NAVIGATING this window to /auth/callback, so there
  // is no callback-event bridge to declare. The previous `onOAuthCallback`
  // here was never implemented in preload.js — `undefined` in every shipped
  // build — so the renderer listener that depended on it could never fire.
  startOAuthRedirect?: () => Promise<{ redirectUri: string }>;

  // Provider sign-in (Claude Code / Codex) through the desktop app's OWN
  // loopback receiver.
  //
  // Two calls rather than one, and the split is the fix rather than an
  // ergonomic choice: this previously went through DaemonService/StartOAuthFlow,
  // a request/response RPC held open across a human's consent screen. It failed
  // at ~15s ("Failed to fetch"), and cancelling it destroyed the daemon's
  // listener, so the browser's redirect hit a closed port. `start` binds the
  // port and returns at once; `wait` spans human time over IPC, which nothing
  // in between can time out.
  startProviderOAuth?: (
    authorizeUrlTemplate: string,
  ) => Promise<{ flowId: string; redirectUri: string }>;
  waitForProviderOAuth?: (
    flowId: string,
  ) => Promise<{ code: string; state: string; redirectUri: string }>;
  cancelProviderOAuth?: (flowId: string) => Promise<unknown>;

  // Integration connection (Slack, Gmail, …): a loopback receiver the API
  // relays the provider's code to, because consent runs in the system browser.
  // Opens nothing; collect the code with waitForProviderOAuth. See
  // web/src/lib/connection-oauth.ts.
  startConnectionOAuthReceiver?: () => Promise<{ flowId: string; redirectUri: string }>;

  // Stripe checkout in a controlled window, so the desktop app can observe the
  // return instead of losing the purchase to the system browser. Optional (see
  // startOAuthRedirect): lib/stripeCheckout feature-detects it.
  openStripeCheckout?: (args: {
    checkoutUrl: string;
    returnUrl: string;
  }) => Promise<{ outcome: "success" | "cancelled" | "dismissed" }>;

  // Auth storage
  authLoad: () => Promise<{
    success: boolean;
    session?: any;
    error?: string;
    /**
     * Present when a stored session existed but could not be turned back into
     * a session — distinct from simply having none. `recoverable: false` means
     * the OS encryption key that wrote the blob is gone, so no retry will ever
     * succeed and the user must sign in again.
     */
    failure?: {
      reason:
        | "decrypt_failed"
        | "corrupt"
        | "invalid"
        | "encryption_unavailable"
        | "read_failed";
      cleared: boolean;
      recoverable: boolean;
    };
  }>;
  authSave: (session: any) => Promise<{ success: boolean; error?: string }>;
  authClear: () => Promise<{ success: boolean; error?: string }>;

  // Logging
  log: (level: string, ...args: unknown[]) => void;

  // Privacy settings
  updatePrivacySettings: (settings: { crashReportingEnabled: boolean; analyticsEnabled: boolean }) => Promise<{ success: boolean; requiresRestart?: boolean; error?: string }>;
  /**
   * Push effective keyboard bindings (shortcut id -> authored binding string)
   * so the native menu's accelerators match the user's remaps.
   */
  updateShortcutBindings?: (
    bindings: Record<string, string>,
    /** Each shortcut's live desktop aliases, by id; absent ids have none. */
    aliases?: Record<string, string[]>,
  ) => Promise<{ success: boolean }>;
  /**
   * The desktop find bar (electron/src/find-bar.js): shown over the calling
   * window, focused, searching that window's page. See src/findBar/protocol.ts.
   */
  findInPage?: {
    open: (request: FindBarOpenRequest) => Promise<{ success: boolean }>;
  };
  getPrivacySettings: () => Promise<{ crashReportingEnabled: boolean; analyticsEnabled: boolean }>;

  // Browser API
  browser?: {
    createTab: (id: string, url: string) => Promise<{ success: boolean; error?: string }>;
    closeTab: (id: string) => Promise<{ success: boolean; error?: string }>;
    setActiveTab: (id: string) => Promise<{ success: boolean; error?: string }>;
    navigateTab: (id: string, url: string) => Promise<{ success: boolean; error?: string }>;
    goBack: (id: string) => Promise<{ success: boolean; error?: string }>;
    goForward: (id: string) => Promise<{ success: boolean; error?: string }>;
    reload: (id: string) => Promise<{ success: boolean; error?: string }>;
    setBounds: (bounds: { x: number; y: number; width: number; height: number }) => Promise<{ success: boolean; error?: string }>;
    onTabUpdate: (callback: (data: { id: string; title?: string; url?: string; favicon?: string; isLoading?: boolean; canGoBack?: boolean; canGoForward?: boolean }) => void) => () => void;
  };

  // Desktop sign-in through forge's sign-in handoff (lib/desktop-forge-sign-in.ts):
  // the main process opens the system browser and receives the code on a
  // loopback listener. Optional: desktop builds before the handoff lack it.
  forgeAuth?: {
    signIn: () => Promise<{ success: boolean; error?: string; subject?: string; email?: string; name?: string }>;
    signOut: () => Promise<{ success: boolean; error?: string }>;
    sessionChanged: () => Promise<{ success: boolean }>;
    // Fires when the main process's session changes (signed in, out, or ended
    // at the server): a refetch trigger for /auth/session, not data.
    onChanged?: (callback: (payload: { signedIn: boolean }) => void) => () => void;
    // The terminal websocket, relayed by the main process (lib/desktop-terminal-socket.ts).
    terminal?: {
      // id: the renderer's own id for the socket, which every event carries.
      open: (query: string, id?: string) => Promise<{ success: boolean; id?: string; error?: string }>;
      send: (id: string, data: string) => void;
      close: (id: string, code?: number, reason?: string) => Promise<{ success: boolean }>;
      onEvent: (
        callback: (event: { id: string; type: "open" | "message" | "error" | "close"; data?: string; code?: number; reason?: string; wasClean?: boolean }) => void,
      ) => () => void;
    };
  };

  platform: string;
  isDevelopment: boolean;
}

/**
 * Canonical shape for the runtime config Electron's preload script injects
 * onto `window.RELIANT_CONFIG`. This is the single source of truth — do NOT
 * re-declare this shape elsewhere. The preload script (electron/src/preload.js)
 * builds this object and assigns it to the window.
 *
 * The Window property is optional because the config is injected asynchronously
 * after page load (and in plain-browser/dev contexts it may never be set).
 */
export interface ReliantConfig {
  grpcPort: number;
  grpcUrl: string;
  // Daemon-gateway URL, injected by the Electron preload's buildConfig() from
  // BackendManager.gatewayUrl. Empty string when the gateway is left to be
  // derived from the API URL. Consumers: cli-commands.ts, to render a daemon
  // start command that dials the gateway rather than the api-server.
  gatewayUrl?: string;
  isElectron: boolean;
  platform: string;
  isDev: boolean;
  useTLS: boolean;
  temporalUIPort?: number;
  controlPlaneURL?: string;
  // Port the local daemon is listening on, injected by the Electron
  // preload's buildConfig() from the get-backend-status IPC response.
  // null until the backend reports it; absent entirely in plain-browser
  // dev. Consumers (AppInitializer, ModernApp) read it only to detect
  // daemon readiness.
  daemonPort?: number | null;
}

declare global {
  interface Window {
    electronAPI: ElectronAPI;
    RELIANT_CONFIG?: ReliantConfig;
    /** Only on the desktop find bar's own page (electron/src/find-bar-preload.js). */
    findBarAPI?: FindBarAPI;
    /**
     * The desktop app's versions (electron/src/preload.js desktopVersions),
     * each present only when it looks like a version.
     */
    forgeDesktop?: {
      readonly appVersion?: string;
      readonly electronVersion?: string;
      readonly chromiumVersion?: string;
    };
  }
}