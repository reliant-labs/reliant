// Copyright (c) 2026 Reliant Labs

/**
 * The fixture's status page says only what forge's renderer would for the
 * same data: the headline by OverallOf's rules (forge pkg/statuspage
 * state.go), and the shop story's page in the renderer's words, so the
 * preview dialog's "exactly what visitors would see" holds in the demo.
 */

import { describe, expect, it } from "vitest";

import { overallOf, renderPreviewPage, type PreviewComponent, type PreviewState } from "../model/statusPageHtml";
import { shopStatusAnswers, STATUS_PAGE_ENV } from "../model/status";

const NOW = Date.UTC(2026, 11, 23, 9, 30, 0);

const states = (...list: PreviewState[]) => list.map((state) => ({ state }));

describe("overallOf (forge's OverallOf)", () => {
  it.each<[string, PreviewState[], PreviewState, string]>([
    ["all operational", ["operational", "operational"], "operational", "All systems operational"],
    ["one degraded, one under maintenance, nothing out", ["operational", "degraded", "maintenance"], "degraded", "Degraded performance"],
    ["one outage", ["operational", "outage", "degraded"], "outage", "Partial outage"],
    ["all out", ["outage", "outage"], "outage", "Major outage"],
    ["maintenance only", ["operational", "maintenance"], "maintenance", "Maintenance in progress"],
    ["no data anywhere", ["no_data", "no_data"], "no_data", "No data yet"],
    ["some without data", ["operational", "no_data"], "no_data", "Some systems have no recent data"],
    ["no components", [], "no_data", "No components"],
  ])("%s", (_, list, state, message) => {
    expect(overallOf(states(...list))).toEqual({ state, message });
  });
});

describe("the shop story's page", () => {
  const html = shopStatusAnswers(NOW).previewHtml(STATUS_PAGE_ENV)!;
  const text = html.replace(/<style>[\s\S]*?<\/style>/, "").replace(/<[^>]+>/g, "");

  it("headlines Degraded performance: Checkout degraded, Order tracking under maintenance, nothing out", () => {
    expect(html).toContain('<section class="banner s-degraded"');
    expect(html).toContain('<span class="said">Degraded performance</span>');
    expect(text).not.toContain("Partial outage");
    // render.go detail: the open incident and the maintenance, joined, linked to their notices.
    expect(html).toContain(
      '<p class="detail"><a href="#incident-si-checkout-failing">1 incident</a> and <a href="#maintenance-sm-order-tracking-db">maintenance on Order tracking</a> in progress, below.</p>'
    );
  });

  it("writes each part in the renderer's words", () => {
    expect(text).toContain("Under maintenance");
    expect(text).toContain("Set by our team");
    expect(text).toContain("Maintenance in progress");
    expect(text).toContain("Current incidents");
    // The measured notice: the icon sits between the name and the word, as in forge's template.
    expect(text).toMatch(/Checkout:\s+degraded/);
    expect(text).toContain("Status set by our team");
    expect(text).toContain("Past incidents");
    expect(text).toContain("Order confirmation emails were delayed");
    expect(text).toMatch(/Major impact · Checkout · Since Dec 23, \d{1,2}:\d{2} (AM|PM) UTC/);
    expect(text).toMatch(/In progress · Order tracking · Dec 23, [^(]+ UTC \(2 hours\) · ends in about/);
    expect(html).toContain('<ul class="legend" aria-label="Daily bars: availability">');
    // The agent's draft window is not published, and a hidden update never shows.
    expect(text).not.toContain("Rebuilding the storefront search index");
    expect(text).not.toContain("mail-relay-2.internal");
    expect(text).not.toContain("A fix is rolling out now");
  });

  it("all operational and nothing posted: the renderer's empty sentences", () => {
    const page = renderPreviewPage({ title: "T", generatedAt: new Date(NOW), components: [{ name: "Website", state: "operational", days: [] }], incidents: [], maintenance: [] });
    expect(page).toContain('<span class="said">All systems operational</span>');
    expect(page).not.toContain('class="detail"');
    expect(page).toContain("No incidents reported.");
    expect(page).toContain("No recent incidents.");
  });

  it("a page with one component out says Partial outage, as forge would", () => {
    const components: PreviewComponent[] = [
      { name: "API", state: "outage", days: [] },
      { name: "Website", state: "operational", days: [] },
    ];
    const page = renderPreviewPage({ title: "T", generatedAt: new Date(NOW), components, incidents: [], maintenance: [] });
    expect(page).toContain('<span class="said">Partial outage</span>');
    // The outage is its own notice under Current incidents, so "No incidents reported." is not said.
    expect(page).not.toContain("No incidents reported.");
    expect(page).toContain("No recent incidents.");
    expect(page).toContain("Detected automatically by our monitors");
  });
});
