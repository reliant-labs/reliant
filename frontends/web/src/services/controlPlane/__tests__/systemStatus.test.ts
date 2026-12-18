// Copyright (c) 2026 Reliant Labs

/**
 * Where the status page and its summary are, and reading the summary: on only
 * with a control plane and a status page, quiet on any failure.
 */

import { afterEach, describe, expect, it, vi } from "vitest";

import { fetchStatusSummary, openStatusPage, resolveSystemStatusLinks } from "../systemStatus";

describe("resolveSystemStatusLinks", () => {
  it("puts the summary on the control plane and the page where the config says", () => {
    expect(resolveSystemStatusLinks("https://admin.reliantapi.com", "https://status.reliantlabs.io")).toEqual({
      pageUrl: "https://status.reliantlabs.io/",
      summaryUrl: "https://admin.reliantapi.com/status/v1/summary.json",
    });
  });

  it("keeps a control plane's path prefix and drops its trailing slash", () => {
    expect(resolveSystemStatusLinks("http://127.0.0.1:8180/cp/", "http://localhost:5173")?.summaryUrl).toBe(
      "http://127.0.0.1:8180/cp/status/v1/summary.json",
    );
  });

  it("is off without a control plane (self-hosted) or without a status page", () => {
    expect(resolveSystemStatusLinks("", "https://status.reliantlabs.io")).toBeNull();
    expect(resolveSystemStatusLinks("https://admin.reliantapi.com", "")).toBeNull();
    expect(resolveSystemStatusLinks("https://admin.reliantapi.com", "  ")).toBeNull();
  });

  it("is off for a value that is not an http(s) URL", () => {
    expect(resolveSystemStatusLinks("https://admin.reliantapi.com", "status.reliantlabs.io")).toBeNull();
    expect(resolveSystemStatusLinks("https://admin.reliantapi.com", "javascript:alert(1)")).toBeNull();
    expect(resolveSystemStatusLinks("ftp://admin.example.test", "https://status.reliantlabs.io")).toBeNull();
  });
});

describe("fetchStatusSummary", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("GETs the summary without credentials and parses it", async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ version: 1, status: "outage", components: [] }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(fetchStatusSummary("https://admin.example.test/status/v1/summary.json")).resolves.toEqual({
      status: "outage",
      components: [],
      postedIncidents: [],
    });
    expect(fetchMock).toHaveBeenCalledWith(
      "https://admin.example.test/status/v1/summary.json",
      expect.objectContaining({ credentials: "omit" }),
    );
    const init = (fetchMock.mock.calls[0] as unknown as [string, RequestInit])[1];
    expect(init.headers).toBeUndefined();
  });

  it("answers null for an error status or a body that is not a summary", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("nope", { status: 503 })));
    await expect(fetchStatusSummary("https://admin.example.test/s.json")).resolves.toBeNull();
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(["x"]), { status: 200 })));
    await expect(fetchStatusSummary("https://admin.example.test/s.json")).resolves.toBeNull();
  });
});

describe("openStatusPage", () => {
  it("opens the page outside the app", () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    openStatusPage("https://status.reliantlabs.io/");
    expect(open).toHaveBeenCalledWith("https://status.reliantlabs.io/", "_blank", "noopener,noreferrer");
    open.mockRestore();
  });
});
