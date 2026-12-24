const test = require("node:test");
const assert = require("node:assert");
const fs = require("fs");
const path = require("path");
const { isAllowedMediaRequest, isAllowedMediaCheck, installMediaPermissions } = require("../src/media-permissions");

const APP = ["app://bundle", "http://127.0.0.1:5173"];

test("the app's own renderer may use the microphone", () => {
  assert.strictEqual(isAllowedMediaRequest({ requestingUrl: "app://bundle/chat/abc", mediaTypes: ["audio"], isMainFrame: true }, APP), true);
  assert.strictEqual(isAllowedMediaRequest({ requestingUrl: "http://127.0.0.1:5173/chat/abc", mediaTypes: ["audio"], isMainFrame: true }, APP), true);
});

test("no camera, no screen, even for the app", () => {
  assert.strictEqual(isAllowedMediaRequest({ requestingUrl: "app://bundle/", mediaTypes: ["audio", "video"], isMainFrame: true }, APP), false);
  assert.strictEqual(isAllowedMediaRequest({ requestingUrl: "app://bundle/", mediaTypes: ["video"], isMainFrame: true }, APP), false);
});

test("pages in the embedded browser, other ports and subframes get no microphone", () => {
  assert.strictEqual(isAllowedMediaRequest({ requestingUrl: "https://evil.example/", mediaTypes: ["audio"], isMainFrame: true }, APP), false);
  assert.strictEqual(isAllowedMediaRequest({ requestingUrl: "http://127.0.0.1:5184/", mediaTypes: ["audio"], isMainFrame: true }, APP), false);
  assert.strictEqual(isAllowedMediaRequest({ requestingUrl: "app://bundle/", mediaTypes: ["audio"], isMainFrame: false }, APP), false);
  assert.strictEqual(isAllowedMediaRequest({ requestingUrl: "not a url", mediaTypes: ["audio"] }, APP), false);
});

test("the permission check follows the same rule for media and leaves the rest alone", () => {
  assert.strictEqual(isAllowedMediaCheck("media", "app://bundle", { mediaType: "audio" }, APP), true);
  assert.strictEqual(isAllowedMediaCheck("media", "app://bundle", { mediaType: "video" }, APP), false);
  assert.strictEqual(isAllowedMediaCheck("media", "https://evil.example", { mediaType: "audio" }, APP), false);
  assert.strictEqual(isAllowedMediaCheck("notifications", "https://evil.example", {}, APP), true);
});

test("installs both handlers; other permissions keep Electron's default grant", () => {
  const handlers = {};
  const session = {
    setPermissionRequestHandler: (h) => (handlers.request = h),
    setPermissionCheckHandler: (h) => (handlers.check = h),
  };
  installMediaPermissions(session, () => APP);
  const answers = [];
  handlers.request(null, "notifications", (ok) => answers.push(ok), {});
  handlers.request(null, "media", (ok) => answers.push(ok), { requestingUrl: "app://bundle/", mediaTypes: ["audio"], isMainFrame: true });
  handlers.request(null, "media", (ok) => answers.push(ok), { requestingUrl: "https://evil.example/", mediaTypes: ["audio"], isMainFrame: true });
  assert.deepStrictEqual(answers, [true, true, false]);
  assert.strictEqual(handlers.check(null, "media", "https://evil.example", { mediaType: "audio" }), false);
});

test("macOS: the microphone entitlement and the usage description ship", () => {
  const plist = fs.readFileSync(path.join(__dirname, "..", "build", "entitlements.mac.plist"), "utf8");
  assert.match(plist, /<key>com\.apple\.security\.device\.audio-input<\/key>\s*<true\/>/);
  const common = require("../electron-builder.common.js");
  const config = typeof common === "function" ? common() : common;
  assert.match(String(config.mac.extendInfo.NSMicrophoneUsageDescription), /voice/i);
});
