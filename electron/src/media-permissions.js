/**
 * Who may use the microphone: the app's own renderer, for audio, and nothing
 * else.
 *
 * Voice calls (frontends/web/src/components/Voice) capture the mic with
 * getUserMedia({ audio }). With no permission handler Electron grants every
 * permission request, which would hand the microphone and camera to any page
 * the embedded browser (browser-manager.js) loads, since it shares the
 * default session. So `media` is granted only when it asks for audio alone,
 * from the app's origin (app://bundle packaged, the Vite dev server in dev),
 * in the window's main frame. Every other permission keeps Electron's
 * default (granted), as before this handler existed: notifications,
 * clipboard writes and fullscreen are used by the app, and narrowing them is
 * a separate change.
 *
 * On macOS the OS asks too, once: NSMicrophoneUsageDescription (electron-
 * builder mac.extendInfo) is the prompt's text, and the hardened runtime
 * needs the com.apple.security.device.audio-input entitlement
 * (build/entitlements.mac.plist), or the capture gets silence.
 */

/** "app://bundle" or "http://127.0.0.1:5173": protocol and host, which URL.origin cannot give a custom scheme. */
function originKey(url) {
  try {
    const u = new URL(url);
    return `${u.protocol}//${u.host}`;
  } catch {
    return null;
  }
}

/**
 * Whether a media request may go ahead: audio only (no video, no screen),
 * from one of `appOrigins`, not from a subframe.
 *
 * @param {{ requestingUrl?: string, mediaTypes?: string[], isMainFrame?: boolean }} details
 * @param {string[]} appOrigins
 */
function isAllowedMediaRequest(details, appOrigins) {
  const origin = originKey(details && details.requestingUrl);
  if (!origin || !appOrigins.map(originKey).includes(origin)) return false;
  if (details.isMainFrame === false) return false;
  const types = Array.isArray(details.mediaTypes) ? details.mediaTypes : [];
  // An empty list is a device enumeration; anything but audio is refused.
  return types.every((t) => t === "audio");
}

/**
 * The permission check (navigator.permissions, enumerateDevices) for `media`
 * follows the same rule; others keep the default.
 *
 * @param {string} permission
 * @param {string} requestingOrigin
 * @param {{ mediaType?: string }} details
 * @param {string[]} appOrigins
 */
function isAllowedMediaCheck(permission, requestingOrigin, details, appOrigins) {
  if (permission !== "media") return true;
  const origin = originKey(requestingOrigin);
  if (!origin || !appOrigins.map(originKey).includes(origin)) return false;
  const type = details && details.mediaType;
  return !type || type === "audio" || type === "unknown";
}

/**
 * Installs both handlers on `session`.
 *
 * @param {Electron.Session} session
 * @param {() => string[]} appOrigins resolved per request (the dev port can change)
 * @param {{ warn: Function }} [log]
 */
function installMediaPermissions(session, appOrigins, log) {
  session.setPermissionRequestHandler((_webContents, permission, callback, details) => {
    if (permission !== "media") {
      callback(true);
      return;
    }
    const allowed = isAllowedMediaRequest(details || {}, appOrigins());
    if (!allowed && log) {
      log.warn("[Permissions] Refused media", { origin: originKey(details && details.requestingUrl), mediaTypes: details && details.mediaTypes });
    }
    callback(allowed);
  });
  session.setPermissionCheckHandler((_webContents, permission, requestingOrigin, details) =>
    isAllowedMediaCheck(permission, requestingOrigin, details || {}, appOrigins()),
  );
}

module.exports = { isAllowedMediaRequest, isAllowedMediaCheck, installMediaPermissions, originKey };
