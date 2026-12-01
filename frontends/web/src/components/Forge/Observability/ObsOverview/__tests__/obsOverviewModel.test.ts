// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import type { GraphEdge, GraphNode, RPCCatalog, RPCMethod, ServiceGraph } from "@/services/controlPlane/observability/graphTypes";

import { dailySeries, rowNumber, topEvent } from "../../../Workloads/landing/overviewAnalyticsModel";
import { graphThumbnail, slowestEndpoints, THUMB_H, THUMB_W } from "../obsOverviewModel";

const BOUNDS = [0.01, 0.1, 1];
/** All `count` calls in one bucket: p95 interpolates inside it. */
const hist = (bucket: number, count: number) => ({
  version: 1,
  boundsSeconds: BOUNDS,
  buckets: BOUNDS.concat(Infinity).map((_, i) => (i === bucket ? BigInt(count) : 0n)),
  count: BigInt(count),
  sumSeconds: 1,
});

const method = (id: string, count: number, bucket: number | null, faults = 0): RPCMethod =>
  ({
    id,
    service: id.split("/")[0]!,
    method: id.split("/")[1]!,
    evidence: "observed",
    observedCount: BigInt(count),
    faults: BigInt(faults),
    duration: bucket === null ? undefined : hist(bucket, count),
  }) as unknown as RPCMethod;

const catalog = (methods: RPCMethod[]): RPCCatalog => ({ methods, declaredCatalogs: [], quality: null, declaredStatus: "", unavailableReason: "" });

describe("slowestEndpoints", () => {
  it("ranks by p95, slowest first, and leaves out a method with no histogram or too few calls", () => {
    const rows = slowestEndpoints(
      catalog([method("a.v1.S/Fast", 100, 0), method("a.v1.S/Slow", 100, 2, 3), method("a.v1.S/Mid", 100, 1), method("a.v1.S/NoHist", 100, null), method("a.v1.S/Rare", 2, 2)])
    );
    expect(rows.map((r) => r.method)).toEqual(["Slow", "Mid", "Fast"]);
    expect(rows[0]!.p95Ms).toBeGreaterThan(100);
    expect(rows[0]!.errorRate).toBeCloseTo(0.03);
  });

  it("is empty with no catalog", () => {
    expect(slowestEndpoints(undefined)).toEqual([]);
  });
});

describe("graphThumbnail", () => {
  const node = (id: string, kind: GraphNode["kind"]): GraphNode => ({ id, envId: "e", kind, label: id, parentId: "", rpcId: "", sourceUnavailableReason: "" });
  const edge = (source: string, target: string, count: number, faults: number): GraphEdge =>
    ({ id: `${source}-${target}`, source, target, envId: "e", kind: "sync", evidence: "observed", rpcId: "", unit: "server_request", viewpoint: "server", cohort: "c", count: BigInt(count), faults: BigInt(faults), userOutcomes: 0n, cancelled: 0n, unknownStatus: 0n, matched: 0n, unmatched: 0n, exemplars: [], firstSeenMs: 0, lastSeenMs: 0 }) as GraphEdge;
  const graph: ServiceGraph = {
    nodes: [node("web", "frontend"), node("api", "process"), node("db", "database")],
    edges: [edge("web", "api", 100, 5), edge("api", "db", 100, 0)],
    quality: null,
    window: null,
  };

  it("fits every node in the frame and marks a failing link", () => {
    const thumb = graphThumbnail(graph);
    expect(thumb.nodes).toHaveLength(3);
    for (const n of thumb.nodes) {
      expect(n.x).toBeGreaterThanOrEqual(0);
      expect(n.x).toBeLessThanOrEqual(THUMB_W);
      expect(n.y).toBeGreaterThanOrEqual(0);
      expect(n.y).toBeLessThanOrEqual(THUMB_H);
    }
    expect(thumb.links.find((l) => l.id.startsWith("web"))?.failing).toBe(true);
    expect(thumb.links.find((l) => l.id.startsWith("api"))?.failing).toBe(false);
  });

  it("is empty with no graph", () => {
    expect(graphThumbnail(undefined)).toEqual({ nodes: [], links: [] });
  });
});

describe("the Analytics box's reads", () => {
  const result = (over: object) => ({ kind: "sql", unit: "", series: [], columns: [], rows: [], stepSeconds: 0, truncated: false, funnelSteps: [], issues: [], sessions: [], seriesMeta: [], seriesTotal: 0, warnings: [], ...over }) as never;

  it("reads a one-row answer by column", () => {
    expect(rowNumber(result({ columns: ["users", "events"], rows: [{ group: {}, values: [42, 900] }] }), "events")).toBe(900);
    expect(rowNumber(undefined, "users")).toBeNull();
  });

  it("takes the per-day values and their days from a series, else from the rows", () => {
    expect(dailySeries(result({ series: [{ label: "users", group: {}, timestamps: [1, 2], values: [3, 4], value: null }] }))).toEqual({ timestamps: [1, 2], values: [3, 4] });
    const day = Date.UTC(2026, 10, 20) / 1000;
    expect(
      dailySeries(result({ columns: ["users"], rows: [{ group: { t: "2026-11-20 00:00:00" }, values: [5] }, { group: { t: "2026-11-21T00:00:00Z" }, values: [6] }, { group: {}, values: [7] }] }))
    ).toEqual({ timestamps: [day, day + 86_400], values: [5, 6] });
    expect(dailySeries(undefined)).toEqual({ timestamps: [], values: [] });
  });

  it.each([
    { timestamps: [1], values: [3, 4] },
    { timestamps: [1, 2], values: [3] },
    { timestamps: [1], values: [] },
    { timestamps: [], values: [3] },
  ])("rejects mismatched daily arrays: %j", (series) => {
    expect(dailySeries(result({ series: [{ ...series, label: "users", group: {}, value: null }] }))).toEqual({ timestamps: [], values: [] });
  });

  it("sorts shuffled daily pairs, retaining nulls without mutating the series", () => {
    const series = { label: "users", group: {}, timestamps: [3, 1, 2], values: [30, 10, null], value: null };
    expect(dailySeries(result({ series: [series] }))).toEqual({ timestamps: [1, 2, 3], values: [10, null, 30] });
    expect(series.timestamps).toEqual([3, 1, 2]);
    expect(series.values).toEqual([30, 10, null]);
  });

  it("drops non-finite daily timestamps together with their values", () => {
    const series = { timestamps: [NaN, 2, Infinity, 1, -Infinity], values: [90, 20, 80, 10, 70] };
    expect(dailySeries(result({ series: [series] }))).toEqual({ timestamps: [1, 2], values: [10, 20] });
    expect(dailySeries(result({ series: [{ timestamps: [NaN], values: [90] }] }))).toEqual({ timestamps: [], values: [] });
  });

  it("sorts shuffled SQL days and drops unparseable days", () => {
    const day = Date.UTC(2026, 10, 20) / 1000;
    const rows = [{ group: { t: "2026-11-21" }, values: [6] }, { group: { t: "invalid" }, values: [99] }, { group: { t: "2026-11-20" }, values: [5] }];
    expect(dailySeries(result({ columns: ["users"], rows }))).toEqual({ timestamps: [day, day + 86_400], values: [5, 6] });
  });

  it("names the most-sent custom event, skipping forge's own", () => {
    const events = result({ columns: ["events", "users", "last_seen"], rows: [{ group: { event: "page_view" }, values: [500, 1, 0] }, { group: { event: "product.add_to_cart" }, values: [120, 1, 0] }] });
    expect(topEvent(events)).toEqual({ name: "add_to_cart", events: 120 });
    expect(topEvent(result({ rows: [] }))).toBeNull();
  });

  it("reads names as product_events stores them, without `product.`, skipping forge's reserved prefixes", () => {
    const rows = [
      { group: { event: "page_viewed" }, values: [900, 1, 0] },
      { group: { event: "auth_signed_in" }, values: [400, 1, 0] },
      { group: { event: "flag_evaluated" }, values: [300, 1, 0] },
      { group: { event: "view_product" }, values: [250, 1, 0] },
      { group: { event: "add_to_cart" }, values: [120, 1, 0] },
    ];
    expect(topEvent(result({ columns: ["events", "users", "last_seen"], rows }))).toEqual({ name: "view_product", events: 250 });
    // Only forge's own events: the app sends none of its own.
    expect(topEvent(result({ columns: ["events", "users", "last_seen"], rows: rows.slice(0, 3) }))).toBeNull();
  });
});
