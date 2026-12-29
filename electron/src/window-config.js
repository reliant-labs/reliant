const { app } = require('electron');
const path = require('path');

/**
 * Shared window configuration to ensure consistency across all BrowserWindow instances.
 * This prevents bugs where settings (like webviewTag) are added to one window creation
 * path but not another.
 */

/**
 * Get the preload script path based on whether the app is packaged
 */
function getPreloadPath() {
  return app.isPackaged
    ? path.join(process.resourcesPath, 'preload.js')
    : path.join(__dirname, 'preload.js');
}

/**
 * The preload of the find bar's view (find-bar.js), packaged beside preload.js.
 */
function getFindBarPreloadPath() {
  return app.isPackaged
    ? path.join(process.resourcesPath, 'find-bar-preload.js')
    : path.join(__dirname, 'find-bar-preload.js');
}

/**
 * The find bar view's webPreferences: its own preload, which exposes only the
 * find bar's channels, and none of the window's capabilities (no webview tag).
 */
function getFindBarWebPreferences() {
  return {
    nodeIntegration: false,
    contextIsolation: true,
    sandbox: true,
    spellcheck: false,
    preload: getFindBarPreloadPath(),
  };
}

/**
 * The flag that hands the app's version to the preload, which exposes it to the
 * page as window.forgeDesktop.appVersion (preload.js, desktopVersions). The
 * sandboxed preload cannot call app.getVersion(); it can read process.argv.
 */
const DESKTOP_VERSION_ARG = '--reliant-app-version=';
const NATIVE_TITLE_BAR_ARG = '--reliant-native-title-bar';

// On macOS 27, Electron's custom drag region can swallow the mouse-down
// without moving the window, and subsequent keys may not reach the page.
// Use AppKit's own title bar rather than recreating window drags in JS.
// Electron returns the macOS product version; os.release() is the Darwin kernel.
function usesNativeTitleBar(platform = process.platform, systemVersion = process.getSystemVersion?.()) {
  return platform === 'darwin' && Number(systemVersion?.split('.')[0]) >= 27;
}

/**
 * Common webPreferences for all BrowserWindows
 * These settings are security-critical and should be consistent across all windows
 */
function getWebPreferences() {
  return {
    nodeIntegration: false,
    contextIsolation: true,
    spellcheck: true,
    enableRemoteModule: false,
    webviewTag: true, // Required for browser embedding feature
    preload: getPreloadPath(),
    additionalArguments: [
      DESKTOP_VERSION_ARG + app.getVersion(),
      ...(usesNativeTitleBar() ? [NATIVE_TITLE_BAR_ARG] : []),
    ],
  };
}

/**
 * Common window options shared across all windows
 */
function getCommonWindowOptions(variant = 'hidden') {
  return {
    minWidth: 800,
    minHeight: 600,
    icon: path.join(__dirname, '../build/icon.png'),
    show: false, // Windows start hidden until ready
    ...getTitleBarOptions(variant),
  };
}

function getTitleBarOptions(variant, platform = process.platform, systemVersion = process.getSystemVersion?.()) {
  if (usesNativeTitleBar(platform, systemVersion)) {
    return { frame: true, titleBarStyle: 'default' };
  }
  return {
    frame: false,
    titleBarStyle: platform === 'darwin' && variant === 'inset' ? 'hiddenInset' : 'hidden',
    trafficLightPosition: { x: 12, y: 12 },
  };
}

module.exports = {
  DESKTOP_VERSION_ARG,
  NATIVE_TITLE_BAR_ARG,
  usesNativeTitleBar,
  getPreloadPath,
  getFindBarPreloadPath,
  getFindBarWebPreferences,
  getWebPreferences,
  getCommonWindowOptions,
  getTitleBarOptions,
};
