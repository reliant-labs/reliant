// @vitest-environment node
import { readFileSync } from "node:fs";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Engine, resetBrowserKeyWarning } from "./engine.js";
import { FakeEngine } from "./test/fake-engine.js";
import { ENGINE_SDK_CLIENT_ID, ENGINE_SDK_VERSION } from "./version.js";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  resetBrowserKeyWarning();
});

describe("Engine", () => {
  it("names itself and sends the credential on every call, the stream included", async () => {
    const fake = new FakeEngine();
    const engine = new Engine({ apiKey: "rlat_app", baseUrl: "https://engine.test", fetch: fake.fetch });
    const run = await engine.runs.start({ workflow: "triage" });
    for await (const ev of engine.runs.events(run.id)) void ev;

    expect(fake.requests.map((r) => r.procedure)).toEqual([
      "/reliant.engine.v1.EngineRunService/StartRun",
      "/reliant.engine.v1.EngineRunService/StreamRunEvents",
    ]);
    for (const r of fake.requests) {
      expect(r.headers.get("authorization")).toBe("Bearer rlat_app");
      expect(r.headers.get("reliant-client")).toBe(ENGINE_SDK_CLIENT_ID);
    }
  });

  it("asks a credential function on every call, so a refreshed token is used", async () => {
    const fake = new FakeEngine();
    let n = 0;
    const engine = new Engine({ sessionToken: () => `rlat_session_${++n}`, fetch: fake.fetch });
    fake.addRun("run_a");
    await engine.runs.get("run_a");
    await engine.runs.get("run_a");
    expect(fake.requests.map((r) => r.headers.get("authorization"))).toEqual([
      "Bearer rlat_session_1",
      "Bearer rlat_session_2",
    ]);
  });

  it("refuses an apiKey and a sessionToken together", () => {
    expect(() => new Engine({ apiKey: "a", sessionToken: "b" })).toThrow(/either an apiKey or a sessionToken/);
  });

  it("warns loudly, once, when an app key is used in a browser", () => {
    vi.stubGlobal("window", {});
    vi.stubGlobal("document", {});
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    new Engine({ apiKey: "rlat_app" });
    new Engine({ apiKey: "rlat_app" });
    expect(warn).toHaveBeenCalledTimes(1);
    expect(String(warn.mock.calls[0]?.[0])).toMatch(/app key.*browser.*session token/s);
  });

  it("does not warn for a session token in a browser, an app key on a server, or when allowed", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    new Engine({ apiKey: "rlat_app" }); // node: no window, no document
    vi.stubGlobal("window", {});
    vi.stubGlobal("document", {});
    new Engine({ sessionToken: "rlat_session" });
    new Engine({ apiKey: "rlat_app", dangerouslyAllowBrowser: true });
    expect(warn).not.toHaveBeenCalled();
  });

  it("carries its package.json version", () => {
    const pkg = JSON.parse(readFileSync(new URL("../package.json", import.meta.url), "utf8")) as {
      name: string;
      version: string;
    };
    expect(pkg.name).toBe("@reliantlabs/engine");
    expect(ENGINE_SDK_VERSION).toBe(pkg.version);
  });
});
