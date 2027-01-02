import { formatFigure, type ValueUnit } from "@reliantlabs/app-core/format-figure";
import { useQuery } from "@tanstack/react-query";
import { Pressable, StyleSheet, Text, View } from "react-native";
import type { ControlPlaneReadError, EnvironmentScope } from "../../lib/control-plane-read";
import type { InsightsDays } from "../../lib/insights-view";
import {
  readTrend,
  type Figure,
  type OverviewPanelSpec,
  type TopEvent,
  type TrendDay,
} from "../../lib/product-overview";
import { useLargeText } from "../../lib/large-text";
import { usePalette } from "../../lib/theme";
import { Row, Section } from "./parts";

type Read<T> = { data?: T; error?: ControlPlaneReadError["kind"] };

const rangeName = (days: InsightsDays) => (days === 1 ? "24 hours" : `${days} days`);

export function RangeControl({
  options,
  days,
  onChange,
}: {
  options: readonly InsightsDays[];
  days: InsightsDays;
  onChange: (days: InsightsDays) => void;
}) {
  const c = usePalette();
  const large = useLargeText();
  return (
    <View
      accessibilityRole="tablist"
      accessibilityLabel="Time range"
      style={[styles.ranges, { backgroundColor: c.surface }]}
    >
      {options.map((option) => {
        const selected = option === days;
        return (
          <Pressable
            key={option}
            accessibilityRole="tab"
            accessibilityLabel={`Last ${rangeName(option)}`}
            accessibilityState={{ selected }}
            onPress={() => onChange(option)}
            style={[styles.range, selected && { backgroundColor: c.background }]}
          >
            <Text
              style={[
                styles.rangeName,
                { color: selected ? c.ink : c.quiet, fontWeight: selected ? "600" : "400" },
              ]}
            >
              {large ? (option === 1 ? "24h" : `${option}d`) : rangeName(option)}
            </Text>
          </Pressable>
        );
      })}
    </View>
  );
}

// Web has room to explain the abbreviations; a card here does not.
const SHORT: Record<string, string> = { DAU: "Daily", WAU: "Weekly", MAU: "Monthly" };

export function FigureCard({
  scope,
  days,
  panel,
  read,
  shown,
  columns,
}: {
  scope: EnvironmentScope;
  days: InsightsDays;
  panel: OverviewPanelSpec;
  read: Read<Figure[]>;
  shown: boolean;
  columns: number;
}) {
  const c = usePalette();
  // A day's bar needs whole days: the last 24 hours has none.
  const charted = days > 1 && !!panel.trendSql;
  const trend = useQuery({
    queryKey: ["trend", scope.project, scope.environmentId, days, panel],
    queryFn: ({ signal }) => readTrend(scope, days, panel, signal),
    // After the number it belongs to, so the numbers never wait for charts.
    enabled: shown && charted && !!read.data,
    staleTime: 60_000,
  });
  const format = (value: number | null) =>
    formatFigure(value, panel.unit as ValueUnit, panel.exact);
  const [lead, ...rest] = read.data ?? [];
  const value = lead ? format(lead.value) : undefined;
  const under = rest.map(
    (figure) => `${SHORT[figure.label] ?? figure.label} ${format(figure.value)}`,
  );
  const state =
    read.error && !read.data
      ? "Couldn’t load. Pull down to try again."
      : read.data
        ? "No data"
        : "Loading";
  return (
    <View style={[styles.cell, { width: `${100 / columns}%` }]}>
      <View style={[styles.figure, { backgroundColor: c.rail, borderColor: c.border }]}>
        <View
          accessible
          accessibilityLabel={[`${panel.title}: ${value ?? state}`, ...under].join(", ")}
          style={styles.copy}
        >
          <Text style={[styles.title, { color: c.quiet }]}>{panel.title}</Text>
          {value !== undefined ? (
            <Text style={[styles.value, { color: c.ink }]}>{value}</Text>
          ) : state === "Loading" ? (
            <View style={[styles.waiting, { backgroundColor: c.surface }]} />
          ) : (
            <Text style={[styles.meta, { color: c.quiet }]}>{state}</Text>
          )}
          {under.length ? (
            <View style={styles.under}>
              {under.map((figure) => (
                <Text key={figure} style={[styles.meta, { color: c.quiet }]}>
                  {figure}
                </Text>
              ))}
            </View>
          ) : null}
        </View>
        {charted && value !== undefined ? (
          trend.data?.length ? (
            <TrendBars title={panel.title} days={trend.data} format={format} />
          ) : (
            <View style={styles.chart}>
              {trend.isError ? (
                <Text style={[styles.meta, { color: c.quiet }]}>Couldn’t load the chart</Text>
              ) : null}
            </View>
          )
        ) : null}
      </View>
    </View>
  );
}

const dayName = (at: number) =>
  new Date(at).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });

/** One bar per UTC day. A day without a value is a gap, and a zero is a line. */
function TrendBars({
  title,
  days,
  format,
}: {
  title: string;
  days: TrendDay[];
  format: (value: number | null) => string;
}) {
  const c = usePalette();
  const top = days.reduce((best, day) => ((day.value ?? 0) > (best.value ?? 0) ? day : best));
  const most = top.value ?? 0;
  const span = `${dayName(days[0].at)} to ${dayName(days[days.length - 1].at)}`;
  return (
    <View
      accessible
      accessibilityRole="image"
      accessibilityLabel={`${title} by day, ${span}. ${
        most > 0 ? `Highest ${format(most)} on ${dayName(top.at)}.` : "None on any day."
      }`}
      style={styles.chart}
    >
      {days.map((day) => (
        <View
          key={day.at}
          style={[
            styles.bar,
            day.value !== null && {
              height: most > 0 ? Math.max(1, (day.value / most) * CHART_HEIGHT) : 1,
              backgroundColor: day.value > 0 ? c.chart : c.border,
              opacity: day.partial && day.value > 0 ? 0.45 : 1,
            },
          ]}
        />
      ))}
    </View>
  );
}

const count = (value: number) => value.toLocaleString("en-US");

export function TopEvents({ read, app }: { read: Read<TopEvent[]>; app: string }) {
  const c = usePalette();
  const most = Math.max(1, ...(read.data ?? []).map((event) => event.people));
  return (
    <Section title="Top events" detail={`What people do most in ${app}`}>
      {!read.data ? (
        <Row
          title={read.error ? "Couldn’t load events. Pull down to try again." : "Loading events…"}
        />
      ) : read.data.length === 0 ? (
        <Row
          title="No events of its own yet"
          subtitle={`Page views and sign-ins aren’t listed here. Ask an agent to record what people do in ${app}.`}
        />
      ) : (
        read.data.map((event, index) => {
          const people = `${count(event.people)} ${event.people === 1 ? "person" : "people"}`;
          const times = `${count(event.events)} ${event.events === 1 ? "time" : "times"}`;
          return (
            <View
              key={event.name}
              accessible
              accessibilityLabel={`${event.name}: ${people}, ${times}`}
              style={[
                styles.event,
                index > 0 && { borderTopWidth: StyleSheet.hairlineWidth, borderColor: c.border },
              ]}
            >
              <Text style={[styles.eventName, { color: c.ink }]}>{event.name}</Text>
              <Text style={[styles.meta, { color: c.quiet }]}>{`${people} · ${times}`}</Text>
              <View style={[styles.share, { backgroundColor: c.surface }]}>
                <View
                  style={[
                    styles.shareFill,
                    { backgroundColor: c.chart, width: `${(event.people / most) * 100}%` },
                  ]}
                />
              </View>
            </View>
          );
        })
      )}
    </Section>
  );
}

const CHART_HEIGHT = 40;
const styles = StyleSheet.create({
  ranges: { flexDirection: "row", borderRadius: 12, padding: 3, maxWidth: 420, width: "100%" },
  range: {
    flex: 1,
    minHeight: 44,
    alignItems: "center",
    justifyContent: "center",
    borderRadius: 9,
    paddingHorizontal: 4,
    paddingVertical: 4,
  },
  rangeName: { fontSize: 15, textAlign: "center" },
  cell: { padding: 5 },
  figure: {
    flexGrow: 1,
    justifyContent: "space-between",
    gap: 10,
    borderRadius: 16,
    borderWidth: StyleSheet.hairlineWidth,
    padding: 14,
  },
  copy: { gap: 3 },
  title: { fontSize: 14 },
  value: { fontSize: 28, fontWeight: "600", fontVariant: ["tabular-nums"] },
  // Each label wraps together with its number.
  under: { flexDirection: "row", flexWrap: "wrap", columnGap: 10 },
  waiting: { height: 28, width: "60%", borderRadius: 6, marginVertical: 3 },
  meta: { fontSize: 13 },
  chart: { height: CHART_HEIGHT, flexDirection: "row", alignItems: "flex-end", gap: 2 },
  bar: { flex: 1, borderTopLeftRadius: 1.5, borderTopRightRadius: 1.5 },
  event: { paddingHorizontal: 16, paddingVertical: 11, gap: 3 },
  eventName: { fontSize: 16 },
  share: { height: 4, borderRadius: 2, overflow: "hidden", marginTop: 4 },
  shareFill: { height: 4, borderRadius: 2 },
});
