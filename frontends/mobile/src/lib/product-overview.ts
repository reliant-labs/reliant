import {
  controlPlaneRead,
  PRODUCT_OVERVIEW,
  type EnvironmentScope,
  type OverviewSource,
} from "./control-plane-read";

// Web's Overview, read the way web reads it: the control plane serves the
// dashboard with each panel's statement, and runs the statement it is sent.
// Nothing here defines a metric, so a number cannot drift from web's.

/** The headline figures, in web's order. An app's Overview may lack some. */
const FIGURES = ["visitors", "signups", "active", "conversion"];
const TOP_EVENTS = "top-features";
const DAY_MS = 86_400_000;

export type OverviewPanelSpec = {
  id: string;
  title: string;
  sql: string;
  trendSql?: string;
  unit: string;
  exact: boolean;
};
export type ProductOverview = { figures: OverviewPanelSpec[]; topEvents?: OverviewPanelSpec };
/** `value` is null when the server had nothing to divide or compare: not zero. */
export type Figure = { label: string; value: number | null };
/** `partial`: the day is only partly inside the range. */
export type TrendDay = { at: number; value: number | null; partial: boolean };
export type TopEvent = { name: string; people: number; events: number };

type Json = Record<string, unknown>;

function record(value: unknown): Json {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error("Invalid analytics response");
  return value as Json;
}

function list(value: unknown): unknown[] {
  if (value === undefined) return [];
  if (!Array.isArray(value)) throw new Error("Invalid analytics response");
  return value;
}

const text = (value: unknown) => (typeof value === "string" ? value : "");
/** Proto JSON leaves a zero out, and writes NaN and infinity as strings. */
const number = (value: unknown) =>
  value === undefined ? 0 : typeof value === "number" && Number.isFinite(value) ? value : null;

function spec(value: unknown): OverviewPanelSpec | undefined {
  const panel = record(value);
  if (panel.kind !== "sql" || !text(panel.id) || !text(panel.sql)) return undefined;
  const display = panel.display === undefined ? {} : record(panel.display);
  return {
    id: text(panel.id),
    title: text(panel.title) || text(panel.id),
    sql: text(panel.sql),
    trendSql: text(panel.trendSql) || undefined,
    unit: text(panel.unit),
    exact: display.exact === true,
  };
}

// The server allows an organization 6 reads at once, shared with everyone
// looking at it on the web, so the phone never takes more than half of them.
const AT_ONCE = 3;
let running = 0;
const waiting: (() => void)[] = [];

async function inTurn<T>(signal: AbortSignal, read: () => Promise<T>): Promise<T> {
  if (running < AT_ONCE) running += 1;
  else
    await new Promise<void>((resolve, reject) => {
      const start = () => {
        signal.removeEventListener("abort", leave);
        resolve();
      };
      const leave = () => {
        const index = waiting.indexOf(start);
        if (index >= 0) waiting.splice(index, 1);
        reject(new Error("Analytics read interrupted"));
      };
      if (signal.aborted) return leave();
      signal.addEventListener("abort", leave);
      waiting.push(start);
    });
  try {
    return await read();
  } finally {
    const next = waiting.shift();
    if (next) next();
    else running -= 1;
  }
}

/** Which copy web would open: the app's own release copy, else the built-in. */
async function overviewSource(
  scope: EnvironmentScope,
  signal: AbortSignal,
): Promise<OverviewSource> {
  const body = record(await controlPlaneRead({ dashboards: scope }, signal));
  const released = list(body.dashboards).some((value) => {
    const summary = record(value);
    const ref = record(summary.ref ?? {});
    const source = summary.source ?? ref.source;
    return (
      ref.key === PRODUCT_OVERVIEW && (source === "DASHBOARD_SOURCE_GENERATED" || source === 1)
    );
  });
  return released ? "generated" : "builtin";
}

export async function getProductOverview(
  scope: EnvironmentScope,
  signal: AbortSignal,
): Promise<ProductOverview> {
  const source = await overviewSource(scope, signal);
  const { orgId, project } = scope;
  const body = record(
    await controlPlaneRead({ productOverview: { orgId, project, source } }, signal),
  );
  const panels = list(record(body.spec ?? {}).panels)
    .map(spec)
    .filter((panel) => panel !== undefined);
  return {
    figures: FIGURES.flatMap((id) => panels.find((panel) => panel.id === id) ?? []),
    topEvents: panels.find((panel) => panel.id === TOP_EVENTS),
  };
}

const query = (
  scope: EnvironmentScope,
  days: number,
  panel: { id: string; sql: string; unit: string },
  signal: AbortSignal,
) =>
  inTurn(signal, async () =>
    record(await controlPlaneRead({ overviewPanel: { ...scope, days, panel } }, signal)),
  );

function rows(body: Json): { group: Json; values: (number | null)[] }[] {
  return list(body.rows).map((value) => {
    const row = record(value);
    const missing = new Set(list(row.missingValueIndexes));
    return {
      group: record(row.group ?? {}),
      values: list(row.values).map((item, index) => (missing.has(index) ? null : number(item))),
    };
  });
}

/** The panel's headline first, then any figures that go under it. */
export async function readFigures(
  scope: EnvironmentScope,
  days: number,
  panel: OverviewPanelSpec,
  signal: AbortSignal,
): Promise<Figure[]> {
  const body = await query(scope, days, panel, signal);
  const first = rows(body)[0];
  return list(body.columns).map((label, index) => ({
    label: text(label),
    value: first?.values[index] ?? null,
  }));
}

/** One value per UTC day of the range. A day with no row had nothing to count. */
export async function readTrend(
  scope: EnvironmentScope,
  days: number,
  panel: OverviewPanelSpec,
  signal: AbortSignal,
): Promise<TrendDay[]> {
  const { id, trendSql, unit } = panel;
  if (!trendSql) return [];
  const body = await query(scope, days, { id: `${id}.trend`, sql: trendSql, unit }, signal);
  const points = new Map<number, number | null>();
  for (const value of list(record(list(body.series)[0] ?? {}).points)) {
    const point = record(value);
    const at = Date.parse(text(point.time));
    if (!Number.isFinite(at)) throw new Error("Invalid analytics response");
    points.set(Math.floor(at / DAY_MS) * DAY_MS, point.null === true ? null : number(point.value));
  }
  if (!points.size) return [];
  const now = Date.now();
  const start = now - days * DAY_MS;
  const trend: TrendDay[] = [];
  for (let at = Math.floor(start / DAY_MS) * DAY_MS; at < now; at += DAY_MS)
    trend.push({
      at,
      // No visits is zero visitors, but it is no conversion rate at all.
      value: points.has(at) ? points.get(at)! : unit === "percent" ? null : 0,
      partial: at < start || at + DAY_MS > now,
    });
  return trend;
}

export async function readTopEvents(
  scope: EnvironmentScope,
  days: number,
  panel: OverviewPanelSpec,
  signal: AbortSignal,
): Promise<TopEvent[]> {
  const body = await query(scope, days, panel, signal);
  const columns = list(body.columns);
  const people = columns.indexOf("People");
  const events = columns.indexOf("Events");
  if (columns.length && (people < 0 || events < 0)) throw new Error("Invalid analytics response");
  return rows(body).flatMap(({ group, values }) => {
    const event = text(group.Event);
    return event ? [{ name: event, people: values[people] ?? 0, events: values[events] ?? 0 }] : [];
  });
}
