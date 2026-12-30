// Scaffolded by forge. Yours to own — forge will not overwrite this file.
import { afterEach, beforeEach, describe, expect, it } from "@jest/globals";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";

const withForgeLinks = require("../plugins/with-forge-links");
const { applyAppLinks, resolveSettings, parseLink, CONFIG_FILE } = withForgeLinks;

const HOST = "links.acme.example";
const PATH = "/auth/handoff/callback";
const LINK = `https://${HOST}${PATH}`;
const settings = (over = {}) => ({ link: { host: HOST, path: PATH }, developer: false, ...over });

describe("with-forge-links: applyAppLinks", () => {
  it("does nothing without a link, returning the config untouched", () => {
    const config = { name: "x", ios: { bundleIdentifier: "com.acme.x" } };
    expect(applyAppLinks(config, { link: null, developer: false })).toBe(config);
  });

  it("declares applinks and webcredentials for the host (both services)", () => {
    expect(applyAppLinks({}, settings()).ios.associatedDomains).toEqual([
      `applinks:${HOST}`,
      `webcredentials:${HOST}`,
    ]);
  });

  it("developer mode appends ?mode=developer to both services, and only then", () => {
    expect(applyAppLinks({}, settings({ developer: true })).ios.associatedDomains).toEqual([
      `applinks:${HOST}?mode=developer`,
      `webcredentials:${HOST}?mode=developer`,
    ]);
    for (const entry of applyAppLinks({}, settings()).ios.associatedDomains) {
      expect(entry).not.toContain("mode=developer");
    }
  });

  it("adds one autoVerify https intent filter claiming only the link's exact path", () => {
    const [filter, ...rest] = applyAppLinks({}, settings()).android.intentFilters;
    expect(rest).toHaveLength(0);
    expect(filter).toEqual({
      action: "VIEW",
      autoVerify: true,
      data: [{ scheme: "https", host: HOST, path: PATH }],
      category: ["BROWSABLE", "DEFAULT"],
    });
  });

  it("keeps entitlements and intent filters the app already has", () => {
    const own = { action: "VIEW", data: [{ scheme: "myapp" }], category: ["BROWSABLE", "DEFAULT"] };
    const out = applyAppLinks(
      { ios: { associatedDomains: ["applinks:other.example"] }, android: { intentFilters: [own] } },
      settings(),
    );
    expect(out.ios.associatedDomains).toContain("applinks:other.example");
    expect(out.android.intentFilters).toContainEqual(own);
  });

  it("keeps an app-owned autoVerify filter on the same host for another path", () => {
    const own = {
      action: "VIEW",
      autoVerify: true,
      data: [{ scheme: "https", host: HOST, pathPrefix: "/documents" }],
      category: ["BROWSABLE", "DEFAULT"],
    };
    const out = applyAppLinks({ android: { intentFilters: [own] } }, settings());
    expect(out.android.intentFilters).toContainEqual(own);
    expect(out.android.intentFilters).toHaveLength(2);
  });

  it("is idempotent, and a mode change replaces rather than duplicates", () => {
    const once = applyAppLinks({}, settings({ developer: true }));
    expect(applyAppLinks(once, settings({ developer: true }))).toEqual(once);
    const released = applyAppLinks(once, settings({ developer: false }));
    expect(released.ios.associatedDomains).toEqual([`applinks:${HOST}`, `webcredentials:${HOST}`]);
    expect(released.android.intentFilters).toHaveLength(1);
  });
});

describe("with-forge-links: parseLink", () => {
  it("splits an exact https link into its host and the one path it claims", () => {
    expect(parseLink(LINK)).toEqual({ host: HOST, path: PATH });
  });

  it("refuses anything an association file cannot be served for", () => {
    for (const [bad, why] of [
      ["http://links.acme.example/cb", /exact https URL/],
      ["https://links.acme.example/cb?x=1", /exact https URL/],
      ["https://links.acme.example/cb#f", /exact https URL/],
      ["https://u@links.acme.example/cb", /exact https URL/],
      ["https://*.acme.example/cb", /exact https URL/],
      ["not a url", /exact https URL/],
      ["https://links.acme.example:8443/cb", /bare lowercase hostname/],
      ["https://localhost/cb", /bare lowercase hostname/],
      ["https://10.0.0.1/cb", /bare lowercase hostname/],
      ["https://links.acme.example", /names no path/],
      ["https://links.acme.example/", /names no path/],
    ]) {
      expect(() => parseLink(bad)).toThrow(why);
    }
  });
});

describe("with-forge-links: resolveSettings", () => {
  let root;
  beforeEach(() => {
    root = fs.mkdtempSync(path.join(os.tmpdir(), "forge-links-"));
  });
  afterEach(() => fs.rmSync(root, { recursive: true, force: true }));

  it("is empty with neither the environment nor the file", () => {
    expect(resolveSettings({}, root)).toEqual({ link: null, developer: false });
  });

  it("reads the environment, trimming it", () => {
    expect(
      resolveSettings(
        { FORGE_UNIVERSAL_LINK: ` ${LINK} `, FORGE_APP_LINK_MODE: "developer" },
        root,
      ),
    ).toEqual({
      link: { host: HOST, path: PATH },
      developer: true,
    });
  });

  it("falls back to the file forge writes, and the environment wins", () => {
    fs.writeFileSync(
      path.join(root, CONFIG_FILE),
      JSON.stringify({ FORGE_UNIVERSAL_LINK: LINK, FORGE_APP_LINK_MODE: "developer" }),
    );
    expect(resolveSettings({}, root)).toEqual({
      link: { host: HOST, path: PATH },
      developer: true,
    });
    expect(
      resolveSettings(
        { FORGE_UNIVERSAL_LINK: "https://other.example/cb", FORGE_APP_LINK_MODE: "" },
        root,
      ),
    ).toEqual({ link: { host: "other.example", path: "/cb" }, developer: false });
  });

  it("never takes the file's developer mode for a link from the environment", () => {
    fs.writeFileSync(
      path.join(root, CONFIG_FILE),
      JSON.stringify({ FORGE_UNIVERSAL_LINK: LINK, FORGE_APP_LINK_MODE: "developer" }),
    );
    expect(resolveSettings({ FORGE_UNIVERSAL_LINK: LINK }, root)).toEqual({
      link: parseLink(LINK),
      developer: false,
    });
  });

  it("refuses a link that is not an exact https URL on a bare hostname", () => {
    expect(() =>
      resolveSettings({ FORGE_UNIVERSAL_LINK: "https://app.acme.example:8443/cb" }, root),
    ).toThrow(/bare lowercase hostname/);
  });

  it("ignores a malformed file rather than failing the prebuild", () => {
    fs.writeFileSync(path.join(root, CONFIG_FILE), "{not json");
    expect(resolveSettings({}, root)).toEqual({ link: null, developer: false });
  });
});

describe("with-forge-links: the plugin entry point", () => {
  it("is a function of the config that does nothing in a link-less environment", () => {
    const saved = process.env.FORGE_UNIVERSAL_LINK;
    delete process.env.FORGE_UNIVERSAL_LINK;
    try {
      const config = { name: "x" };
      expect(withForgeLinks(config)).toEqual(config);
    } finally {
      if (saved !== undefined) process.env.FORGE_UNIVERSAL_LINK = saved;
    }
  });
});
