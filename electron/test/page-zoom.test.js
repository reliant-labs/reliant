// The preload tells the page how far it is zoomed (electronAPI.getZoomFactor),
// so it can keep clear of the macOS window buttons, which do not zoom
// (frontends/web useWindowZoom).
const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

test("the page reads the window's own zoom, as it is now", () => {
  const exposed = {};
  let zoom = 1;
  const electron = {
    contextBridge: { exposeInMainWorld: (key, api) => (exposed[key] = api) },
    ipcRenderer: { on: () => {}, once: () => {}, removeListener: () => {}, send: () => {}, invoke: () => Promise.resolve(undefined) },
    webFrame: { getZoomFactor: () => zoom },
  };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, "..", "src", "preload.js"), "utf8"), {
    require: () => electron,
    window: { addEventListener: () => {}, postMessage: () => {}, dispatchEvent: () => {}, location: { origin: "app://bundle" } },
    process: { platform: "darwin", argv: [], versions: {} },
    console: { log() {}, info() {}, warn() {}, error() {}, debug() {} },
    setTimeout: () => {},
    Date,
  });
  assert.equal(exposed.electronAPI.getZoomFactor(), 1);
  zoom = 1.2;
  assert.equal(exposed.electronAPI.getZoomFactor(), 1.2);
});
