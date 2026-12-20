// The contract of visitor identity and attribution: what is captured from the
// landing URL, how an outbound link is stamped, when `user_identified` fires,
// how app.client is chosen, and that none of it runs without consent.
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

const RID = "0b8f3c2e-6a1d-4f7e-9c55-2d1e8a7b4c90";

class FakeStorage {
  readonly data = new Map<string, string>();
  getItem(k: string) {
    return this.data.get(k) ?? null;
  }
  setItem(k: string, v: string) {
    this.data.set(k, v);
  }
}

type Attribution = typeof import("./attribution.js");
type Track = typeof import("./track.js");

let storage: FakeStorage;

function stubWindow(extra: Record<string, unknown> = {}) {
  storage = new FakeStorage();
  vi.stubGlobal("window", { localStorage: storage, ...extra });
}

// Each load is a fresh page: module state is gone, storage persists.
async function load(): Promise<{ a: Attribution; k: Track }> {
  vi.resetModules();
  return {
    a: await import("./attribution.js"),
    k: await import("./track.js"),
  };
}

// Transform the module graph once, outside any test: a cold import takes
// seconds on a loaded machine, and inside the first test it ran against that
// test's 5s timeout. load() then re-evaluates from the transform cache.
beforeAll(() => load(), 60_000);

beforeEach(() => stubWindow());
afterEach(() => vi.unstubAllGlobals());

describe("parseAttribution", () => {
  it("reads rid and the five utm parameters", async () => {
    const { a } = await load();
    expect(
      a.parseAttribution(
        `?rid=${RID}&utm_source=news&utm_medium=email&utm_campaign=launch&utm_term=t&utm_content=c&other=x`,
      ),
    ).toEqual({
      rid: RID,
      utm_source: "news",
      utm_medium: "email",
      utm_campaign: "launch",
      utm_term: "t",
      utm_content: "c",
    });
  });

  it("ignores a malformed rid, blank values, and bounds the rest", async () => {
    const { a } = await load();
    expect(a.parseAttribution("?rid=<script>&utm_source=%20")).toEqual({});
    const long = "x".repeat(500);
    expect(
      a.parseAttribution(`?utm_campaign=${long}`).utm_campaign,
    ).toHaveLength(a.MAX_ATTRIBUTION_VALUE_CHARS);
  });
});

describe("captureAttribution", () => {
  it("stores rid and utm from the URL and adopts rid as the visitor id", async () => {
    const { a } = await load();
    const id = a.captureAttribution({
      search: `?rid=${RID}&utm_source=news`,
    });
    expect(id).toBe(RID);
    expect(a.getAttribution()).toEqual({ rid: RID, utm_source: "news" });
    expect(JSON.parse(storage.data.get(a.ATTRIBUTION_STORAGE_KEY)!)).toEqual({
      rid: RID,
      utm_source: "news",
    });
  });

  it("keeps what was stored when a later visit carries nothing, and replaces it when one does", async () => {
    const first = await load();
    first.a.captureAttribution({ search: `?rid=${RID}&utm_source=news` });

    const second = await load();
    second.a.captureAttribution({ search: "" });
    expect(second.a.getAttribution()).toEqual({
      rid: RID,
      utm_source: "news",
    });

    const third = await load();
    third.a.captureAttribution({ search: "?utm_source=ads" });
    expect(third.a.getAttribution()).toEqual({ utm_source: "ads" });
  });

  it("keeps the first stored record for good with touch: first", async () => {
    const first = await load();
    first.a.captureAttribution({ search: "?utm_source=news", touch: "first" });

    const second = await load();
    second.a.captureAttribution({ search: "?utm_source=ads", touch: "first" });
    expect(second.a.getAttribution()).toEqual({ utm_source: "news" });
  });

  it("stores the first campaign a visitor brings with touch: first", async () => {
    const first = await load();
    first.a.captureAttribution({ search: "", touch: "first" });
    expect(storage.data.has(first.a.ATTRIBUTION_STORAGE_KEY)).toBe(false);

    const second = await load();
    second.a.captureAttribution({ search: "?utm_source=ads", touch: "first" });
    expect(second.a.getAttribution()).toEqual({ utm_source: "ads" });
  });

  it("mints a stable anonymous visitor id when there is no rid", async () => {
    const first = await load();
    const id = first.a.captureAttribution({ search: "" });
    expect(id).toMatch(/^[A-Za-z0-9_-]{8,64}$/);

    const second = await load();
    expect(second.a.captureAttribution({ search: "" })).toBe(id);
  });

  it("adopts the visitor id an app already keeps under visitorIdStorageKey", async () => {
    const { a } = await load();
    storage.setItem("reliant.visitor_id", "landing-visitor-1");
    expect(
      a.captureAttribution({
        search: "",
        visitorIdStorageKey: "reliant.visitor_id",
      }),
    ).toBe("landing-visitor-1");
  });

  it("stores nothing after disableTelemetry", async () => {
    const { a, k } = await load();
    k.disableTelemetry();
    expect(a.captureAttribution({ search: `?rid=${RID}` })).toBe("");
    expect(storage.data.size).toBe(0);
  });

  it("survives blocked storage", async () => {
    vi.stubGlobal("window", {
      get localStorage(): never {
        throw new Error("blocked");
      },
    });
    const { a } = await load();
    expect(() =>
      a.captureAttribution({ search: `?rid=${RID}&utm_source=s` }),
    ).not.toThrow();
    expect(a.getAttribution()).toEqual({ rid: RID, utm_source: "s" });
  });
});

describe("withAttribution", () => {
  it("appends rid and captured utm, keeping existing parameters", async () => {
    const { a } = await load();
    a.captureAttribution({ search: `?rid=${RID}&utm_source=news&utm_term=t` });

    const out = new URL(a.withAttribution("https://app.example.com/x?a=1"));
    expect(out.searchParams.get("a")).toBe("1");
    expect(out.searchParams.get("rid")).toBe(RID);
    expect(out.searchParams.get("utm_source")).toBe("news");
    expect(out.searchParams.get("utm_term")).toBe("t");
    expect(out.searchParams.has("utm_medium")).toBe(false);
  });

  it("does not overwrite a parameter the URL already carries", async () => {
    const { a } = await load();
    a.captureAttribution({ search: `?rid=${RID}&utm_source=news` });
    const out = new URL(
      a.withAttribution("https://app.example.com/?utm_source=pinned"),
    );
    expect(out.searchParams.get("utm_source")).toBe("pinned");
  });

  it("leaves relative, non-http and unparsable URLs alone", async () => {
    const { a } = await load();
    a.captureAttribution({ search: `?rid=${RID}` });
    for (const u of ["/docs", "mailto:a@b.c", "not a url", ""]) {
      expect(a.withAttribution(u)).toBe(u);
    }
  });

  it("is the identity before telemetry starts and after it is disabled", async () => {
    const { a, k } = await load();
    const url = "https://app.example.com/";
    expect(a.withAttribution(url)).toBe(url);

    a.captureAttribution({ search: `?rid=${RID}` });
    expect(a.withAttribution(url)).not.toBe(url);

    k.disableTelemetry();
    expect(a.withAttribution(url)).toBe(url);
  });
});

describe("takeIdentifyProps", () => {
  it("returns visitor_id and utm once per user, and again for a different user", async () => {
    const { a } = await load();
    a.captureAttribution({ search: `?rid=${RID}&utm_campaign=launch` });

    expect(a.takeIdentifyProps("user-1")).toEqual({
      visitor_id: RID,
      utm_campaign: "launch",
    });
    expect(a.takeIdentifyProps("user-1")).toBeNull();
    expect(a.takeIdentifyProps("user-2")).not.toBeNull();
  });

  it("does not repeat across page loads for the same user", async () => {
    const first = await load();
    first.a.captureAttribution({ search: `?rid=${RID}` });
    expect(first.a.takeIdentifyProps("user-1")).not.toBeNull();

    const second = await load();
    second.a.captureAttribution({ search: "" });
    expect(second.a.takeIdentifyProps("user-1")).toBeNull();
  });

  it("never identifies an empty user, or without attribution running", async () => {
    const { a } = await load();
    expect(a.takeIdentifyProps("user-1")).toBeNull();
    a.captureAttribution({ search: "" });
    expect(a.takeIdentifyProps("")).toBeNull();
  });
});

describe("detectAppClient", () => {
  it("honours an explicit value", async () => {
    const { a } = await load();
    expect(a.detectAppClient("landing")).toBe("landing");
  });

  it("is web by default and electron inside Electron", async () => {
    const { a } = await load();
    expect(a.detectAppClient()).toBe("web");

    stubWindow({ process: { versions: { electron: "31.0.0" } } });
    expect(a.detectAppClient()).toBe("electron");

    stubWindow();
    vi.stubGlobal("navigator", {
      userAgent: "Mozilla/5.0 Electron/31.0.0 Safari",
    });
    expect(a.detectAppClient()).toBe("electron");
  });
});

describe("referrer host and entry page", () => {
  it("parses ref and lp from the URL, shaped", async () => {
    const { a } = await load();
    expect(
      a.parseAttribution("?ref=News.YCombinator.com&lp=/products/forge"),
    ).toEqual({
      ref: "news.ycombinator.com",
      lp: "/products/forge",
    });
    expect(a.parseAttribution("?ref=https://evil.example/x&lp=/a?b")).toEqual(
      {},
    );
  });

  it("takes them from the visit itself: another site's host, this page's path", async () => {
    const { a } = await load();
    expect(
      a.selfVisit("https://news.ycombinator.com/item?id=1", {
        host: "example.com",
        pathname: "/pricing",
      }),
    ).toEqual({ ref: "news.ycombinator.com", lp: "/pricing" });
    expect(
      a.selfVisit("https://example.com/blog", {
        host: "example.com",
        pathname: "/",
      }),
    ).toEqual({ lp: "/" });
    expect(
      a.selfVisit("not a url", { host: "example.com", pathname: "/x?y" }),
    ).toEqual({});
  });
});

describe("setTelemetryOrg", () => {
  it("stamps the org beside the user, only in the identified and full tiers", async () => {
    const { k } = await load();
    const orgs: string[] = [];
    k.setTelemetrySink({
      track() {},
      setUser() {},
      setOrg: (id) => orgs.push(id),
      disable() {},
    });
    k.setTelemetryOrg("org-1");
    expect(orgs).toEqual(["org-1"]);
    k.setTelemetryOrg("someone@example.com"); // never an email
    expect(orgs).toEqual(["org-1", ""]);
    k.setAnalyticsMode("aggregate");
    k.setTelemetryOrg("org-2");
    expect(orgs).toEqual(["org-1", ""]); // aggregate carries no ids
  });
});

describe("withAttribution below the full tier", () => {
  it("passes the visit only to this page's host or a named site", async () => {
    stubWindow({
      location: {
        search: "?utm_source=launch",
        host: "www.example.com",
        hostname: "www.example.com",
        pathname: "/",
      },
    });
    const { a } = await load();
    expect(a.withAttribution("https://www.example.com/pricing")).toBe(
      "https://www.example.com/pricing?utm_source=launch",
    );
    expect(a.withAttribution("https://app.example.com/")).toBe(
      "https://app.example.com/",
    );
    expect(
      a.withAttribution("https://app.example.com/", { sites: ["example.com"] }),
    ).toBe("https://app.example.com/?utm_source=launch");
    expect(
      a.withAttribution("https://example.com.evil.test/", {
        sites: ["example.com"],
      }),
    ).toBe("https://example.com.evil.test/");
    expect(
      a.withAttribution("https://notexample.com/", { sites: ["example.com"] }),
    ).toBe("https://notexample.com/");
  });
});

describe("ad click ids (the ads purpose)", () => {
  const GCLID = "Cj0KCQiA-abc_123";
  const FBCLID = "IwAR2xYz_09-q";

  it("parses Google click ids as given and turns fbclid into Meta's fbc", async () => {
    const { a } = await load();
    expect(
      a.parseAdClicks(
        `?gclid=${GCLID}&gbraid=g1&wbraid=w1&fbclid=${FBCLID}&utm_source=x`,
        1_700_000_000_123,
      ),
    ).toEqual({
      gclid: GCLID,
      gbraid: "g1",
      wbraid: "w1",
      fbc: `fb.1.1700000000123.${FBCLID}`,
    });
    // An explicit fbc (an app receiving the landing site's handoff) wins.
    expect(
      a.parseAdClicks(`?fbc=fb.1.1600000000000.abc&fbclid=${FBCLID}`, 1),
    ).toEqual({ fbc: "fb.1.1600000000000.abc" });
    // Malformed values are dropped.
    expect(
      a.parseAdClicks("?gclid=a%20b&fbc=fb.x.1.abc&fbclid=jane%40example.com"),
    ).toEqual({});
    expect(a.fbcFromFbclid(FBCLID, 0)).toBeUndefined();
  });

  it("keeps nothing without grantAdsConsent", async () => {
    const { a } = await load();
    a.captureAttribution({ search: `?gclid=${GCLID}&utm_source=ads` });
    expect(a.getAdClicks()).toEqual({});
    expect(storage.data.has(a.AD_CLICKS_STORAGE_KEY)).toBe(false);
    // The campaign is captured as before, and never carries the click id.
    expect(a.getAttribution()).toEqual(
      expect.not.objectContaining({ gclid: expect.anything() }),
    );
  });

  it("keeps click ids under the ads purpose, apart from the campaign and off every event", async () => {
    const { a } = await load();
    a.grantAdsConsent();
    a.captureAttribution({
      search: `?gclid=${GCLID}&fbclid=${FBCLID}&utm_source=ads`,
    });
    const clicks = a.getAdClicks();
    expect(clicks.gclid).toBe(GCLID);
    expect(clicks.fbc).toMatch(new RegExp(`^fb\\.1\\.\\d{13}\\.${FBCLID}$`));
    expect(JSON.parse(storage.data.get(a.AD_CLICKS_STORAGE_KEY)!)).toEqual(
      clicks,
    );
    expect(Object.keys(a.getAttribution())).not.toContain("gclid");
    const props = a.takeIdentifyProps("user-1")!;
    expect(JSON.stringify(props)).not.toContain(GCLID);
    expect(JSON.stringify(props)).not.toContain(FBCLID);
  });

  it("captures this page's click ids when consent arrives after the start", async () => {
    stubWindow({
      location: {
        search: `?gclid=${GCLID}`,
        host: "www.example.com",
        hostname: "www.example.com",
        pathname: "/",
      },
    });
    const { a } = await load();
    a.captureAttribution();
    expect(a.getAdClicks()).toEqual({});
    a.grantAdsConsent();
    expect(a.getAdClicks()).toEqual({ gclid: GCLID });
  });

  it("replaces click ids on a new click (last click), even with touch: first", async () => {
    const first = await load();
    first.a.grantAdsConsent();
    first.a.captureAttribution({ search: `?gclid=old1`, touch: "first" });

    const second = await load();
    second.a.grantAdsConsent();
    second.a.captureAttribution({ search: "", touch: "first" });
    expect(second.a.getAdClicks()).toEqual({ gclid: "old1" });

    const third = await load();
    third.a.grantAdsConsent();
    third.a.captureAttribution({ search: `?wbraid=new2`, touch: "first" });
    expect(third.a.getAdClicks()).toEqual({ wbraid: "new2" });
  });

  it("is never in effect under GPC or DNT", async () => {
    vi.stubGlobal("navigator", { globalPrivacyControl: true, userAgent: "" });
    const { a } = await load();
    a.grantAdsConsent();
    a.captureAttribution({ search: `?gclid=${GCLID}` });
    expect(a.adsConsentGranted()).toBe(false);
    expect(a.getAdClicks()).toEqual({});
    expect(storage.data.has(a.AD_CLICKS_STORAGE_KEY)).toBe(false);
  });

  it("revokeAdsConsent erases the click ids and keeps the campaign", async () => {
    const { a } = await load();
    a.grantAdsConsent();
    a.captureAttribution({ search: `?gclid=${GCLID}&utm_source=ads` });
    storage.data.set("other", "kept");
    (storage as unknown as { removeItem: (k: string) => void }).removeItem = (
      k: string,
    ) => void storage.data.delete(k);
    a.revokeAdsConsent();
    expect(a.getAdClicks()).toEqual({});
    expect(storage.data.has(a.AD_CLICKS_STORAGE_KEY)).toBe(false);
    expect(a.getAttribution().utm_source).toBe("ads");
    a.captureAttribution({ search: `?gclid=${GCLID}` });
    expect(storage.data.has(a.AD_CLICKS_STORAGE_KEY)).toBe(false);
  });

  it("hands click ids with ads=1 only to a first-party link", async () => {
    stubWindow({
      location: {
        search: "",
        host: "www.example.com",
        hostname: "www.example.com",
        pathname: "/",
      },
    });
    const { a } = await load();
    a.grantAdsConsent();
    a.captureAttribution({ search: `?rid=${RID}&gclid=${GCLID}` });

    const app = new URL(
      a.withAttribution("https://app.example.com/", { sites: ["example.com"] }),
    );
    expect(app.searchParams.get("gclid")).toBe(GCLID);
    expect(app.searchParams.get("ads")).toBe("1");
    expect(app.searchParams.get("rid")).toBe(RID);

    const other = new URL(a.withAttribution("https://partner.test/"));
    expect(other.searchParams.has("gclid")).toBe(false);
    expect(other.searchParams.has("ads")).toBe(false);
    expect(other.searchParams.get("rid")).toBe(RID);
  });
});
