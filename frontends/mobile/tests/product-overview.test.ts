import { beforeEach, expect, it, jest } from "@jest/globals";
import { fetch } from "expo/fetch";
import { setSessionToken } from "../src/lib/auth/session-token";
import {
  getProductOverview,
  readFigures,
  readTopEvents,
  readTrend,
  type OverviewPanelSpec,
} from "../src/lib/product-overview";

jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
const request = jest.mocked(fetch);
const scope = { orgId: "org", project: "shop", environmentId: "env" };
const signal = new AbortController().signal;
const visitors: OverviewPanelSpec = {
  id: "visitors",
  title: "Visitors",
  sql: "SELECT visitors",
  trendSql: "SELECT days",
  unit: "count",
  exact: true,
};
const answer = (body: unknown) =>
  request.mockResolvedValueOnce({ ok: true, redirected: false, json: async () => body } as never);
const sent = (call: number) => {
  const [url, init] = request.mock.calls[call];
  return { rpc: String(url).split("controlplane.v1.")[1], body: JSON.parse(String(init?.body)) };
};

beforeEach(() => {
  setSessionToken("token");
  request.mockReset();
});

it("opens the app's own release copy of web's Overview, else the built-in", async () => {
  const listed = { ref: { key: "product-overview", source: "DASHBOARD_SOURCE_BUILTIN" } };
  const spec = {
    panels: [
      { id: "top-features", title: "Top features", kind: "sql", sql: "SELECT events" },
      { id: "attention", title: "Needs attention", kind: "attention" },
      { id: "signups", title: "Sign-ups", kind: "sql", sql: "SELECT signups", unit: "count" },
      { ...visitors, kind: "sql", display: { exact: true } },
    ],
  };
  answer({ dashboards: [listed] });
  answer({ spec });
  const overview = await getProductOverview(scope, signal);
  expect(sent(0)).toEqual({
    rpc: "DashboardService/ListDashboards",
    body: { orgId: "org", projectId: "shop", envId: "env" },
  });
  expect(sent(1).body.ref.source).toBe("DASHBOARD_SOURCE_BUILTIN");
  // Web's order, with what the phone doesn't draw left out.
  expect(overview.figures.map((panel) => panel.id)).toEqual(["visitors", "signups"]);
  expect(overview.figures[0]).toEqual(visitors);
  expect(overview.topEvents?.sql).toBe("SELECT events");

  answer({
    dashboards: [
      listed,
      { ref: { key: "product-overview" }, source: "DASHBOARD_SOURCE_GENERATED" },
    ],
  });
  answer({});
  expect(await getProductOverview(scope, signal)).toEqual({ figures: [], topEvents: undefined });
  expect(sent(3).body.ref).toEqual({
    source: "DASHBOARD_SOURCE_GENERATED",
    projectId: "shop",
    key: "product-overview",
  });
});

it("runs the served statement for one environment and tells missing from zero", async () => {
  answer({
    columns: ["Active users", "DAU", "WAU"],
    rows: [{ values: [12, 0, 0], missingValueIndexes: [2] }],
  });
  expect(await readFigures(scope, 7, visitors, signal)).toEqual([
    { label: "Active users", value: 12 },
    { label: "DAU", value: 0 },
    { label: "WAU", value: null },
  ]);
  expect(sent(0)).toEqual({
    rpc: "ObservabilityService/QueryPanel",
    body: {
      scope: {
        orgId: "org",
        projectId: "shop",
        envIds: ["env"],
        timeRange: { relative: { last: "604800s" } },
      },
      panel: { id: "visitors", kind: "sql", sql: "SELECT visitors", unit: "count" },
    },
  });
});

it("gives every day of the range a bar, and a rate no value on a day without one", async () => {
  jest.useFakeTimers({ now: Date.parse("2027-01-08T12:00:00Z") });
  try {
    const series = [
      { points: [{ time: "2027-01-03T00:00:00Z", value: 4 }, { time: "2027-01-05T00:00:00Z" }] },
    ];
    answer({ series });
    const trend = await readTrend(scope, 7, visitors, signal);
    expect(sent(0).body.panel).toMatchObject({ id: "visitors.trend", sql: "SELECT days" });
    expect(trend.map((day) => day.value)).toEqual([0, 0, 4, 0, 0, 0, 0, 0]);
    // The range starts and ends at noon.
    expect(trend.map((day) => day.partial)).toEqual([true, ...Array(6).fill(false), true]);
    answer({ series });
    const rate = await readTrend(scope, 7, { ...visitors, unit: "percent" }, signal);
    expect(rate.map((day) => day.value)).toEqual([null, null, 4, null, 0, null, null, null]);
    answer({});
    expect(await readTrend(scope, 7, visitors, signal)).toEqual([]);
  } finally {
    jest.useRealTimers();
  }
});

it("reads top events by column name", async () => {
  answer({
    columns: ["Events", "People"],
    rows: [{ group: { Event: "order_created" }, values: [40, 9] }],
  });
  expect(await readTopEvents(scope, 7, visitors, signal)).toEqual([
    { name: "order_created", people: 9, events: 40 },
  ]);
  answer({});
  expect(await readTopEvents(scope, 7, visitors, signal)).toEqual([]);
  answer({ columns: ["Something else"], rows: [] });
  await expect(readTopEvents(scope, 7, visitors, signal)).rejects.toThrow("Invalid");
});

it("says when an organization has no store yet", async () => {
  request.mockResolvedValueOnce({
    ok: false,
    status: 400,
    json: async () => ({ code: "failed_precondition" }),
  } as never);
  await expect(readFigures(scope, 7, visitors, signal)).rejects.toMatchObject({
    kind: "not-set-up",
  });
});

it("runs at most three panels at once, and a cancelled one never runs", async () => {
  const finish: (() => void)[] = [];
  request.mockImplementation(
    () =>
      new Promise((resolve) => {
        finish.push(() =>
          resolve({ ok: true, redirected: false, json: async () => ({}) } as never),
        );
      }),
  );
  const cancelled = new AbortController();
  const reads = [signal, signal, signal, cancelled.signal, signal].map((each) =>
    readFigures(scope, 7, visitors, each),
  );
  expect(request).toHaveBeenCalledTimes(3);
  cancelled.abort();
  await expect(reads[3]).rejects.toThrow("interrupted");
  expect(request).toHaveBeenCalledTimes(3);
  finish[0]();
  await reads[0];
  await Promise.resolve();
  expect(request).toHaveBeenCalledTimes(4);
  finish.forEach((done) => done());
  await Promise.all([reads[1], reads[2], reads[4]]);
  // Every turn was given back.
  const again = [1, 2, 3].map(() => readFigures(scope, 7, visitors, signal));
  expect(request).toHaveBeenCalledTimes(7);
  finish.slice(4).forEach((done) => done());
  await Promise.all(again);
});
