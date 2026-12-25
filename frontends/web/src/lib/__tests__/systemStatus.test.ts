// Copyright (c) 2026 Reliant Labs

/**
 * Reading the control plane's public status summary (contract version 1,
 * control-plane docs/observability/status-page.md) and deciding when the app
 * says something about it.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  dismissedStatusKey,
  parseStatusSummary,
  rememberStatusDismissed,
  statusNoticeFor,
  watchSystemStatus,
  type StatusSummary,
} from "../systemStatus";

/** A summary as platform-api serves it, history and all. */
function summaryDoc(overrides: Record<string, unknown> = {}, components: unknown[] = []) {
  return {
    version: 1,
    generated_at: "2026-12-17T15:00:00Z",
    status: "operational",
    components: [
      { id: "api", name: "API", status: "operational", since: "2026-12-01T00:00:00Z", uptime_90d: 99.98, days: [{ date: "2026-12-17", uptime: 100 }] },
      { id: "llm-gateway", name: "LLM gateway", status: "operational", since: null, uptime_90d: null, days: [] },
      ...components,
    ],
    incidents: [],
    ...overrides,
  };
}

function summary(status: StatusSummary["status"], components: [string, StatusSummary["status"]][]): StatusSummary {
  return { status, components: components.map(([id, s]) => ({ id, name: id.toUpperCase(), status: s })), postedIncidents: [] };
}

describe("parseStatusSummary", () => {
  it("reads the overall state and each component's id, name and state", () => {
    const doc = summaryDoc({ status: "degraded" });
    (doc.components[1] as { status: string }).status = "outage";
    expect(parseStatusSummary(doc)).toEqual({
      status: "degraded",
      components: [
        { id: "api", name: "API", status: "operational" },
        { id: "llm-gateway", name: "LLM gateway", status: "outage" },
      ],
      postedIncidents: [],
    });
  });

  it("ignores fields it does not know, at the top and in a component", () => {
    const doc = summaryDoc({ maintenance: [{ id: "m1" }], page: { title: "Reliant" } }, [
      { id: "docs", name: "Docs", status: "operational", region: "us", checks: 3 },
    ]);
    expect(parseStatusSummary(doc)?.components.map((c) => c.id)).toEqual(["api", "llm-gateway", "docs"]);
  });

  it("reads an unknown state as unknown and skips a component without an id or name", () => {
    const doc = summaryDoc({ status: "on-fire" }, [
      { id: "workspaces", name: "Workspaces", status: "partial_outage" },
      { name: "No id", status: "outage" },
      { id: "no-name", status: "outage" },
      "not a component",
    ]);
    const parsed = parseStatusSummary(doc);
    expect(parsed?.status).toBe("unknown");
    expect(parsed?.components.at(-1)).toEqual({ id: "workspaces", name: "Workspaces", status: "unknown" });
    expect(parsed?.components).toHaveLength(3);
  });

  it("is null for anything that is not a version-1 summary", () => {
    expect(parseStatusSummary(null)).toBeNull();
    expect(parseStatusSummary("operational")).toBeNull();
    expect(parseStatusSummary([summaryDoc()])).toBeNull();
    expect(parseStatusSummary(summaryDoc({ version: 2 }))).toBeNull();
  });

  it("reads a document without components as having none", () => {
    expect(parseStatusSummary({ status: "operational" })).toEqual({ status: "operational", components: [], postedIncidents: [] });
  });

  it("does not read the probe-detected incidents[] as posted incidents (components[] already says it)", () => {
    const doc = summaryDoc({ incidents: [{ component: "llm-gateway", status: "outage", started_at: "2026-12-17T14:00:00Z" }] });
    expect(parseStatusSummary(doc)?.postedIncidents).toEqual([]);
  });

  it("reads posted_incidents: each incident's step, and its newest update's text and time", () => {
    const doc = summaryDoc({
      posted_incidents: [
        {
          id: "si_1",
          title: "Deploys are queued",
          impact: "major",
          status: "identified",
          components: ["hosted-deploys"],
          started_at: "2026-12-17T14:00:00Z",
          updates: [
            { at: "2026-12-17T14:05:00Z", status: "investigating", body: "Deploys are waiting." },
            { at: "2026-12-17T14:40:00Z", status: "identified", body: "A stuck queue; restarting it." },
          ],
        },
        { id: "si_0", title: "Docs were down", impact: "minor", status: "resolved", components: ["docs"], started_at: "2026-12-10T09:00:00Z", resolved_at: "2026-12-10T10:00:00Z", updates: [] },
      ],
    });
    expect(parseStatusSummary(doc)?.postedIncidents).toEqual([
      { id: "si_1", title: "Deploys are queued", status: "identified", latestUpdate: "A stuck queue; restarting it.", updatedAt: "2026-12-17T14:40:00Z" },
      { id: "si_0", title: "Docs were down", status: "resolved" },
    ]);
  });

  it("reads a summary without posted_incidents (a control plane before them) as having none", () => {
    expect(parseStatusSummary(summaryDoc())?.postedIncidents).toEqual([]);
  });

  it("tolerates a malformed posted_incidents: not a list, or entries without an id and title", () => {
    expect(parseStatusSummary(summaryDoc({ posted_incidents: { id: "si_1" } }))?.postedIncidents).toEqual([]);
    expect(parseStatusSummary(summaryDoc({ posted_incidents: "none" }))?.postedIncidents).toEqual([]);
    const doc = summaryDoc({
      posted_incidents: [null, "si_2", { id: 3, title: "x" }, { id: "si_4" }, { title: "no id" }, { id: "si_5", title: "Kept", status: 7, updates: "not a list" }, { id: "si_6", title: "Odd update", updates: [{ at: 5, body: null }] }],
    });
    expect(parseStatusSummary(doc)?.postedIncidents).toEqual([
      { id: "si_5", title: "Kept", status: "" },
      { id: "si_6", title: "Odd update", status: "" },
    ]);
  });
});

describe("statusNoticeFor", () => {
  it("says nothing while everything is operational", () => {
    expect(statusNoticeFor(summary("operational", [["api", "operational"]]))).toBeNull();
    expect(statusNoticeFor(null)).toBeNull();
  });

  it("says nothing for unknown: a summary that cannot see its probes is not an outage", () => {
    expect(statusNoticeFor(summary("unknown", [["api", "unknown"], ["llm-gateway", "unknown"]]))).toBeNull();
    expect(statusNoticeFor(summary("operational", [["api", "unknown"]]))).toBeNull();
  });

  it("names the degraded components, in the summary's order", () => {
    const notice = statusNoticeFor(summary("degraded", [["api", "degraded"], ["docs", "operational"], ["llm-gateway", "degraded"]]));
    expect(notice?.severity).toBe("degraded");
    expect(notice?.affected.map((c) => c.id)).toEqual(["api", "llm-gateway"]);
  });

  it("is an outage when any component is down, whatever the overall word", () => {
    expect(statusNoticeFor(summary("degraded", [["api", "degraded"], ["llm-gateway", "outage"]]))?.severity).toBe("outage");
    expect(statusNoticeFor(summary("unknown", [["llm-gateway", "outage"]]))?.severity).toBe("outage");
  });

  it("speaks for an overall degraded state with no component named", () => {
    const notice = statusNoticeFor(summary("degraded", [["api", "operational"]]));
    expect(notice).toMatchObject({ severity: "degraded", affected: [] });
  });

  it("keys the notice on the exact state, so a change brings a dismissed one back", () => {
    const a = statusNoticeFor(summary("degraded", [["api", "degraded"]]))!;
    const same = statusNoticeFor(summary("degraded", [["api", "degraded"], ["docs", "operational"]]))!;
    const worse = statusNoticeFor(summary("outage", [["api", "outage"]]))!;
    const another = statusNoticeFor(summary("degraded", [["api", "degraded"], ["docs", "degraded"]]))!;
    expect(same.key).toBe(a.key);
    expect(worse.key).not.toBe(a.key);
    expect(another.key).not.toBe(a.key);
  });

  it("puts posted incidents in the notice and keys it on their newest update", () => {
    const base = summary("operational", [["api", "operational"]]);
    const posted = { id: "inc-1", title: "Slow chat responses", status: "investigating", updatedAt: "2026-12-17T15:00:00Z" };
    const first = statusNoticeFor({ ...base, postedIncidents: [posted] })!;
    expect(first).toMatchObject({ severity: "degraded", affected: [], postedIncidents: [posted] });
    const updated = statusNoticeFor({ ...base, postedIncidents: [{ ...posted, updatedAt: "2026-12-17T15:30:00Z" }] })!;
    expect(updated.key).not.toBe(first.key);
  });

  it("says nothing of a resolved posted incident (the page keeps them 90 days)", () => {
    const base = summary("operational", [["api", "operational"]]);
    const resolved = { id: "inc-0", title: "Docs were down", status: "resolved", updatedAt: "2026-12-10T10:00:00Z" };
    expect(statusNoticeFor({ ...base, postedIncidents: [resolved] })).toBeNull();
    const open = { id: "inc-1", title: "Slow chat responses", status: "monitoring" };
    expect(statusNoticeFor({ ...base, postedIncidents: [open, resolved] })?.postedIncidents).toEqual([open]);
  });
});

describe("dismissal", () => {
  beforeEach(() => localStorage.clear());

  it("remembers the last dismissed key", () => {
    expect(dismissedStatusKey()).toBeNull();
    rememberStatusDismissed("degraded|api:degraded|");
    expect(dismissedStatusKey()).toBe("degraded|api:degraded|");
  });

  it("survives storage that throws", () => {
    const set = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("denied");
    });
    const get = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    expect(() => rememberStatusDismissed("k")).not.toThrow();
    expect(dismissedStatusKey()).toBeNull();
    set.mockRestore();
    get.mockRestore();
  });
});

describe("watchSystemStatus", () => {
  let clock = 0;
  let visibility: DocumentVisibilityState = "visible";
  const now = () => clock;

  beforeEach(() => {
    clock = 1_000_000;
    visibility = "visible";
    vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  });
  afterEach(() => vi.restoreAllMocks());

  const ok = summary("degraded", [["api", "degraded"]]);

  it("reads at start and hands over each summary", async () => {
    const fetchSummary = vi.fn(async () => ok);
    const onSummary = vi.fn();
    const stop = watchSystemStatus({ fetchSummary, onSummary, now });
    await vi.waitFor(() => expect(onSummary).toHaveBeenCalledWith(ok));
    expect(fetchSummary).toHaveBeenCalledTimes(1);
    stop();
  });

  it("reads again on focus only once the last read is old enough", async () => {
    const fetchSummary = vi.fn(async () => ok);
    const onSummary = vi.fn();
    const stop = watchSystemStatus({ fetchSummary, onSummary, now, minGapMs: 60_000 });
    // The first read has landed (one read at a time: a wake during it is dropped).
    await vi.waitFor(() => expect(onSummary).toHaveBeenCalledTimes(1));
    clock += 10_000;
    window.dispatchEvent(new Event("focus"));
    expect(fetchSummary).toHaveBeenCalledTimes(1);
    clock += 60_000;
    window.dispatchEvent(new Event("focus"));
    await vi.waitFor(() => expect(fetchSummary).toHaveBeenCalledTimes(2));
    stop();
  });

  it("never reads while the window is hidden, and reads when it comes back", async () => {
    visibility = "hidden";
    const fetchSummary = vi.fn(async () => ok);
    const stop = watchSystemStatus({ fetchSummary, onSummary: () => {}, now });
    expect(fetchSummary).not.toHaveBeenCalled();
    visibility = "visible";
    document.dispatchEvent(new Event("visibilitychange"));
    await vi.waitFor(() => expect(fetchSummary).toHaveBeenCalledTimes(1));
    stop();
  });

  it("treats a failed or unreadable read as no news", async () => {
    const onSummary = vi.fn();
    const failing = vi.fn(async (): Promise<StatusSummary | null> => {
      throw new TypeError("Failed to fetch");
    });
    const stopA = watchSystemStatus({ fetchSummary: failing, onSummary, now });
    await vi.waitFor(() => expect(failing).toHaveBeenCalled());
    const unreadable = vi.fn(async () => null);
    const stopB = watchSystemStatus({ fetchSummary: unreadable, onSummary, now });
    await vi.waitFor(() => expect(unreadable).toHaveBeenCalled());
    await Promise.resolve();
    expect(onSummary).not.toHaveBeenCalled();
    stopA();
    stopB();
  });

  it("stops listening and drops a read that lands after stop", async () => {
    let resolve: (s: StatusSummary) => void = () => {};
    const fetchSummary = vi.fn(() => new Promise<StatusSummary>((r) => (resolve = r)));
    const onSummary = vi.fn();
    const stop = watchSystemStatus({ fetchSummary, onSummary, now });
    stop();
    resolve(ok);
    await Promise.resolve();
    clock += 10 * 60_000;
    window.dispatchEvent(new Event("focus"));
    expect(onSummary).not.toHaveBeenCalled();
    expect(fetchSummary).toHaveBeenCalledTimes(1);
  });
});
