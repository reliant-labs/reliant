// Copyright (c) 2025 Reliant Labs

/**
 * A time-series chart on uPlot — the one chart primitive of the observability
 * area (sparklines, dashboard lines, latency bands).
 *
 * ── COLOURS COME FROM THE THEME ─────────────────────────────────────────────
 *
 * uPlot draws on a canvas, which cannot read a Tailwind class, so the series
 * and axis colours are resolved from the same CSS variables the classes use
 * (`--primary`, `--destructive`, `--border`…) when the chart is built, and the
 * chart is rebuilt when the colour scheme or light/dark mode changes. A
 * hard-coded hex would be right on one of the fourteen schemes.
 *
 * ── THE CANVAS IS DECORATION; THE CAPTION IS THE CONTENT ────────────────────
 *
 * A canvas says nothing to a screen reader, so every chart is a <figure> whose
 * caption states each series' latest value and range in words. The canvas is
 * aria-hidden. The caption is visually hidden: sighted readers have the
 * canvas, the legend and (for a sparkline) the number beside it.
 *
 * ── MARKERS ─────────────────────────────────────────────────────────────────
 *
 * A marker is a moment on the time axis — a version first seen, or a release
 * promoted, from control-plane DeliveryInsightsService.ListReleases.
 * Each is drawn as a dashed vertical rule, summarized below the plot, and named in the
 * caption. A chart takes them from its `markers` prop or, absent that, from
 * the nearest ObsChartMarkersProvider — the seam that lets one provider put
 * release markers on every time-series chart of the area at once.
 *
 * ── AREA (opt-in) ───────────────────────────────────────────────────────────
 *
 * `area="fill"` tints under every solid series (overlapping, translucent);
 * `area="stacked"` stacks the solid series, so the top edge is their sum and
 * each band is one series' share. Stacking only means something for additive
 * values (counts, rates, sums) — the caller decides, the chart does not guess.
 * A dashed (comparison) series is never stacked or filled, and the caption and
 * the cursor read each series' own value, not the running total.
 *
 * ── BARS, HIGHLIGHT, CURSOR (opt-in) ────────────────────────────────────────
 *
 * `bars` draws one bar per bucket instead of a line: side by side per bucket,
 * or, with `area="stacked"`, stacked into one bar whose height is the total.
 * `highlight` (a series index) dims every other series, without rebuilding the
 * chart, which is how a legend row says which line it is. `onCursor` reports
 * the bucket under the pointer (null when it leaves) so a legend can show the
 * values there, in place of uPlot's own legend.
 *
 * ── EXEMPLARS (opt-in) ──────────────────────────────────────────────────────
 *
 * An exemplar is one sampled observation: a time and the value it had. With
 * `exemplars`, the chart places each at its true (time, value) on the plot,
 * using the chart's own scales (`valToPos`), as a button — a canvas dot could
 * not be focused or clicked, and uPlot's scales are internal. The buttons live
 * in a layer over the plot, outside the aria-hidden canvas. One whose time or
 * value lies outside the axis is not drawn (the axis follows the series, never
 * the exemplars); `onExemplarsPlaced` reports which were, so the caller can show
 * the rest elsewhere.
 *
 * ── HOVER: THE SAMPLE UNDER THE POINTER ─────────────────────────────────────
 *
 * Every chart, a sparkline included, reads the sample under the pointer: the
 * crosshair snaps to it, each series' point there is marked, and a tooltip
 * (ChartTooltip) states its time and each series' value in the chart's unit,
 * through the same formatter as the axis. The mouse drives uPlot's own cursor;
 * a finger taps or drags along the plot (vertical swipes still scroll the
 * page); the keyboard focuses the figure and steps with the arrow keys, Home
 * and End, and Escape clears, with the sample announced in a live region.
 * The state and the gestures are useChartHover's, the arithmetic chartHover's,
 * shared with the SVG charts (HeadlineBars, HeatmapChart). A word-sized line
 * in a table row or beside a figure is this chart too (`compact`, a fixed
 * width from `className`): there is no second sparkline.
 *
 * ── LEGEND: A KEY, NOT A READOUT ────────────────────────────────────────────
 *
 * uPlot's live legend writes the value under the cursor beside each series,
 * so at rest it read "Time: -- Combined: — unit: —": a row of empty values
 * as chrome, and a row that changed width under the pointer. Values belong to
 * the tooltip, which every chart shows on hover. The legend is uPlot's static
 * key (`live: false`): a swatch and a name per series, no time column, no
 * values. A chart of one series has none by default: its panel names it.
 */

import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import "./uplot-theme.css";


import { cn } from "@/lib/utils";
import { useStructurallyStable } from "@/lib/useStructurallyStable";

import { formatValue, type ValueUnit } from "../format";
import { ChartTooltip } from "./ChartTooltip";
import { describeSample, formatSampleTime, indexAtFraction, nearestIndex, sampleRows, type SampleAnchor } from "./chartHover";
import { chartToken, tokenColor } from "./chartPalette";
import { useChartHover } from "./useChartHover";

/**
 * A STATUS colour, for a series, band or marker that is one: errors in
 * destructive, an alert band, a neutral comparison in muted. Anything
 * categorical ("which series") takes the shared palette instead: `color`, or by
 * position when neither is set (chartPalette.ts). Green and red are never dealt
 * as "the next series".
 */
export type ChartTone = "destructive" | "warning" | "success" | "muted";

export interface ChartSeries {
  label: string;
  values: (number | null)[];
  tone?: ChartTone;
  /**
   * A palette token (a CSS custom property holding an HSL triplet, such as
   * `--chart-3`) that wins over `tone`: the dashboard series palette.
   */
  color?: string;
  /**
   * Drawn dashed and unfilled: a comparison (the previous period, or the
   * window before the current release), laid over the series it compares.
   */
  dashed?: boolean;
  /** Drawn dotted (still filled, still stacked): a series whose colour repeats an earlier one's. */
  dotted?: boolean;
}

/** One sampled observation, placed on the plot at its time and value. */
export interface ChartExemplar {
  /** Epoch seconds. */
  timeSec: number;
  /** In the axis' unit. */
  value: number;
  /** A solid dot (it has something to open) or a hollow one. */
  solid?: boolean;
  /** The dot's accessible name. */
  label: string;
}

/** Where a placed exemplar sits, in CSS pixels from the plot's top-left. */
export interface PlacedExemplar {
  index: number;
  x: number;
  y: number;
}

interface ExemplarLayout {
  /** The plot area within the chart, CSS pixels. */
  left: number;
  top: number;
  width: number;
  height: number;
  dots: PlacedExemplar[];
}

const NO_LAYOUT: ExemplarLayout = { left: 0, top: 0, width: 0, height: 0, dots: [] };

/**
 * A stretch of the time axis to shade: an alert firing. Drawn as a tinted
 * band behind the series, summarized below the plot and named in the caption.
 */
export interface ChartBand {
  /** Epoch seconds. */
  startSec: number;
  endSec: number;
  label: string;
  tone?: ChartTone;
}

const TONE_VAR: Record<ChartTone, string> = {
  destructive: "--destructive",
  warning: "--warning",
  success: "--success",
  muted: "--muted-foreground",
};

/** A moment on the time axis: a deploy, a version first seen. */
export interface ChartMarker {
  /** Epoch seconds. */
  timeSec: number;
  /** Short, included in the annotation summary ("v1.8.2"). */
  label: string;
  /** Longer, for the caption ("prod promoted v1.8.2"). Defaults to `label`. */
  description?: string;
  tone?: ChartTone;
}

const ObsChartMarkersContext = createContext<readonly ChartMarker[]>([]);

/** Puts `markers` on every chart below that does not pass its own. */
export function ObsChartMarkersProvider({ markers, children }: { markers: readonly ChartMarker[]; children: ReactNode }) {
  return <ObsChartMarkersContext.Provider value={markers}>{children}</ObsChartMarkersContext.Provider>;
}

/** The markers the nearest provider puts on charts — for a chart that adds its own to them. */
export function useInheritedChartMarkers(): readonly ChartMarker[] {
  return useContext(ObsChartMarkersContext);
}

export interface UPlotChartProps {
  /** Epoch seconds, shared by every series. */
  timestamps: number[];
  series: ChartSeries[];
  unit?: ValueUnit;
  /**
   * How a value reads, where `unit` is not precise enough (coverage to one
   * decimal: "74.2%"). It replaces the unit's formatter everywhere the chart
   * writes a value: the axis, the tooltip and the caption.
   */
  format?: (value: number) => string;
  height: number;
  /** The figure's accessible name ("Request rate for api"). */
  label: string;
  /** A sparkline: no axes or legend. It still reads the sample under the pointer (a crosshair and a tooltip). */
  compact?: boolean;
  className?: string;
  /**
   * Moments to mark. Absent: the area's (ObsChartMarkersProvider). A sparkline
   * draws only markers handed to it here, without labels.
   */
  markers?: readonly ChartMarker[];
  /** Stretches to shade (alerts firing). Sparklines draw them too, without labels. */
  bands?: readonly ChartBand[];
  /**
   * uPlot's own legend: a static key (each series' swatch and name, a click
   * hides it), never values (LEGEND, above). Default: a chart of two or more
   * series; a lone series is named by its panel, and a sparkline has none.
   */
  legend?: boolean;
  /** Fill under the series, or stack them. Absent: today's look (a fill only under a lone series). */
  area?: "fill" | "stacked";
  /** One bar per bucket instead of a line; stacked with `area="stacked"`. */
  bars?: boolean;
  /** Dims every series but this one (an index into `series`); null or absent dims none. */
  highlight?: number | null;
  /** The bucket index under the pointer, and null when the pointer leaves the plot. */
  onCursor?: (index: number | null) => void;
  /** Observations to place on the plot at their value. */
  exemplars?: readonly ChartExemplar[];
  /** A dot was activated; `at` is its bottom-left in viewport pixels, for anchoring a popover. */
  onExemplarOpen?: (index: number, at: { x: number; y: number }) => void;
  /** After each layout: the indexes of the exemplars drawn on the plot. Every other one lies outside the axes. */
  onExemplarsPlaced?: (placed: readonly number[]) => void;
  /**
   * The window that was asked for, in epoch seconds. The x axis spans it, so
   * one bucket sits where it falls in the window instead of filling a
   * viewport sized around itself. Absent: the axis follows the data.
   */
  window?: { startSec: number; endSec: number };
  /**
   * The timestamps are calendar dates (a SQL Date column), not instants: each
   * is that date's midnight in `timezone`. The axis and cursor label them as
   * dates in that zone, whatever zone the browser is in, and a note under the
   * chart says which. `bucketSeconds` names the bucket in that note.
   */
  calendar?: { timezone: "UTC"; bucketSeconds?: number };
  /**
   * Whether the chart reads the sample under the pointer (HOVER, below).
   * Default: yes, a sparkline included. `false` is for a picture that only
   * stands for something else, a preview whose every pixel is a link: no
   * crosshair, no tooltip, and not a stop for the keyboard.
   */
  hover?: boolean;
  /**
   * Charts sharing a key share one cursor (uPlot's cursor sync, matched on
   * the x value): hovering one moves the crosshair on all of them.
   */
  syncKey?: string;
  /**
   * The x values are not instants (training steps, tokens): the axis, the
   * tooltip and the caption read them through this, and the x scale is
   * linear, not time.
   */
  xFormat?: (x: number) => string;
  /**
   * The one-line summary of markers and bands under the plot ("6 releases ·
   * 2 alerts"). Default: shown. Small multiples that share one legend turn
   * it off; the caption read to screen readers still names them.
   */
  annotationSummary?: boolean;
  /** The x axis's own labels, shorter than `xFormat`'s tooltip ("5k" against "step 5,000"). Default: `xFormat`. */
  xAxisFormat?: (x: number) => string;
  /**
   * Drag across the plot to zoom the x axis into that stretch; double-click,
   * or "Reset zoom", to return. Off by default: a sparkline or a preview
   * whose every pixel is a link must not grab the drag.
   */
  zoom?: boolean;
}

const NO_BANDS: readonly ChartBand[] = [];

export function UPlotChart({
  timestamps: timestampsProp,
  series: seriesProp,
  unit,
  format,
  height,
  label,
  compact = false,
  className,
  markers: ownProp,
  bands: bandsProp = NO_BANDS,
  legend,
  area,
  bars = false,
  highlight = null,
  onCursor,
  exemplars: exemplarsProp,
  onExemplarOpen,
  onExemplarsPlaced,
  window: requested,
  calendar: calendarProp,
  hover: hoverable = true,
  syncKey,
  xFormat,
  annotationSummary: showAnnotationSummary = true,
  xAxisFormat,
  zoom = false,
}: UPlotChartProps) {
  // Callers build these arrays afresh on every render, and the chart below is
  // rebuilt whenever one changes identity: a page re-render (a tour step, a
  // tap elsewhere) redrew every chart on it. The same data keeps the same chart.
  const timestamps = useStructurallyStable(timestampsProp);
  const series = useStructurallyStable(seriesProp);
  const own = useStructurallyStable(ownProp);
  const bands = useStructurallyStable(bandsProp);
  const exemplars = useStructurallyStable(exemplarsProp);
  const calendar = useStructurallyStable(calendarProp);
  const hostRef = useRef<HTMLDivElement>(null);
  const [layout, setLayout] = useState<ExemplarLayout | null>(null);
  const layoutKey = useRef("");
  const placedCallback = useRef(onExemplarsPlaced);
  placedCallback.current = onExemplarsPlaced;
  const xFormatRef = useRef(xFormat);
  xFormatRef.current = xFormat;
  const linearX = xFormat !== undefined;
  const xAxisFormatRef = useRef(xAxisFormat ?? xFormat);
  xAxisFormatRef.current = xAxisFormat ?? xFormat;
  // The x range the reader dragged to, or null for the whole extent.
  const zoomRef = useRef<[number, number] | null>(null);
  const [zoomed, setZoomed] = useState(false);
  const resetZoom = useCallback(() => {
    zoomRef.current = null;
    setZoomed(false);
    const chart = chartRef.current;
    if (chart) chart.setScale("x", { min: extentRef.current[0], max: extentRef.current[1] });
  }, []);
  const cursorCallback = useRef(onCursor);
  cursorCallback.current = onCursor;
  // Read through a ref: callers pass a fresh arrow each render, and the chart is not rebuilt for it.
  const formatRef = useRef(format);
  formatRef.current = format;
  const valueText = useCallback(
    (value: number | null | undefined, valueUnit: ValueUnit | undefined) =>
      value === null || value === undefined || !Number.isFinite(value) || !formatRef.current ? formatValue(value, valueUnit) : formatRef.current(value),
    []
  );
  const chartRef = useRef<uPlot | null>(null);
  const figureRef = useRef<HTMLElement>(null);
  const captionId = useId();
  const hintId = useId();
  const themeVersion = useThemeVersion();
  const inherited = useContext(ObsChartMarkersContext);
  const markers = useMemo(
    () => (compact ? (own ? visibleMarkers(own, timestamps) : []) : visibleMarkers(own ?? inherited, timestamps)),
    [compact, own, inherited, timestamps]
  );
  const shown = useMemo(() => visibleBands(bands, timestamps), [bands, timestamps]);
  const requestedStart = requested?.startSec;
  const requestedEnd = requested?.endSec;
  const extent = useMemo(
    () => timeExtent(timestamps, markers, requestedStart === undefined || requestedEnd === undefined ? undefined : { startSec: requestedStart, endSec: requestedEnd }),
    [timestamps, markers, requestedStart, requestedEnd]
  );
  const extentRef = useRef(extent);
  extentRef.current = extent;

  // ── Hover: one highlighted sample, from the mouse (uPlot's cursor), a finger or the keys.
  const hasSample = useCallback((index: number) => series.some((s) => isPresent(s.values[index])), [series]);
  const plotRect = useCallback((): DOMRect | null => {
    const chart = chartRef.current;
    const plot = chart?.over ?? hostRef.current;
    return plot ? plot.getBoundingClientRect() : null;
  }, []);
  const anchorOf = useCallback(
    (index: number): SampleAnchor | null => {
      const rect = plotRect();
      const sec = timestamps[index];
      if (!rect || sec === undefined) return null;
      const chart = chartRef.current;
      const x = chart?.over ? chart.valToPos(sec, "x") : ((sec - extent[0]) / (extent[1] - extent[0] || 1)) * rect.width;
      return { x: rect.left + x, top: rect.top, bottom: rect.bottom };
    },
    [plotRect, timestamps, extent]
  );
  const indexAt = useCallback(
    (clientX: number): number | null => {
      const rect = plotRect();
      if (!rect || rect.width <= 0) return null;
      const left = clientX - rect.left;
      const chart = chartRef.current;
      if (chart?.over) return nearestIndex(timestamps, chart.posToVal(Math.min(Math.max(left, 0), rect.width), "x"));
      return indexAtFraction(timestamps, extent, left / rect.width);
    },
    [plotRect, timestamps, extent]
  );
  // Mirrored cursor hooks are synchronous echoes, not new pointer input. A
  // selection revision also invalidates restorations queued before a clear.
  const mirroringRef = useRef(false);
  const selectionRevision = useRef(0);
  // The keys and a finger move uPlot's cursor too, so its crosshair, points and legend follow.
  const mirrorCursor = useCallback(
    (index: number | null) => {
      selectionRevision.current++;
      const chart = chartRef.current;
      if (!chart?.over || typeof chart.setCursor !== "function") return;
      const sec = index === null ? undefined : timestamps[index];
      mirroringRef.current = true;
      try {
        if (sec === undefined) chart.setCursor({ left: -10, top: -10 });
        else chart.setCursor({ left: chart.valToPos(sec, "x"), top: chart.over.clientHeight / 2 });
      } finally {
        mirroringRef.current = false;
      }
    },
    [timestamps]
  );
  const { hover, show: showSample, bind: hoverBind, plotStyle } = useChartHover({
    rootRef: figureRef,
    length: timestamps.length,
    hasSample,
    anchorOf,
    indexAt,
    onSelect: mirrorCursor,
    nativeMouse: () => !!chartRef.current?.over,
  });
  const showSampleRef = useRef(showSample);
  showSampleRef.current = showSample;
  const heldRef = useRef(hover);
  heldRef.current = hover;
  const mirrorRef = useRef(mirrorCursor);
  mirrorRef.current = mirrorCursor;

  const annotationCounts = [
    markers.length ? `${markers.length} release${markers.length === 1 ? "" : "s"}` : "",
    shown.length ? `${shown.length} alert${shown.length === 1 ? "" : "s"}` : "",
  ].filter(Boolean).join(" · ");
  const annotationSummary = annotationCounts
    ? `${annotationCounts}: ${[...markers.map((m) => m.label), ...shown.map((b) => b.label)].join(", ")}`
    : "";

  // uPlot wants columns: x, then one array per series.
  const stacked = area === "stacked" && !compact;
  const barred = bars && !compact;
  const data = useMemo<uPlot.AlignedData>(
    () => [timestamps, ...(stacked ? stackValues(series) : series.map((s) => s.values))] as uPlot.AlignedData,
    [timestamps, series, stacked]
  );

  useEffect(() => {
    const host = hostRef.current;
    if (!host || timestamps.length === 0) return;
    const palette = readPalette();
    const width = Math.max(host.clientWidth, 40);
    // A palette token wins, then a status tone; otherwise the n-th categorical colour.
    const strokes = series.map((s, index) => palette.resolve(s.color ?? (s.tone ? TONE_VAR[s.tone] : chartToken(index))));
    const solidIndexes = series.flatMap((s, index) => (s.dashed ? [] : [index]));
    const layoutExemplars = (u: uPlot) => {
      if (!exemplars) return;
      const next = layoutOf(u, exemplars);
      const key = JSON.stringify(next);
      if (key === layoutKey.current) return;
      layoutKey.current = key;
      setLayout(next);
    };

    const opts: uPlot.Options = {
      width,
      height,
      pxAlign: false,
      // A calendar date is its UTC midnight: read in the browser's zone it is
      // the previous evening for anyone west of Greenwich.
      ...(calendar ? { tzDate: (ts: number) => uPlot.tzDate(new Date(ts * 1000), calendar.timezone) } : {}),
      cursor: {
        show: hoverable,
        drag: zoom && !compact ? { x: true, y: false, setScale: false } : { x: false, y: false },
        ...(syncKey ? { sync: { key: syncKey, scales: ["x", null] as [string, null] } } : {}),
        // A sparkline is a vertical rule only; a full chart keeps its horizontal guide.
        y: !compact,
        // The crosshair sits on the sample it reads, not between two.
        move: (u: uPlot, left: number, top: number): [number, number] => {
          if (left < 0) return [left, top];
          const x = (u.data[0] as ArrayLike<number>)[u.posToIdx(left)];
          return x === undefined ? [left, top] : [u.valToPos(x, "x"), top];
        },
      },
      focus: { alpha: 0.2 },
      legend: { show: legend ?? (!compact && series.length > 1), live: false },
      // The x axis reaches a marker in the last (or first) bucket's span: a
      // promotion 10 minutes ago is in the window even when the newest
      // bucket starts 20 minutes ago.
      scales: {
        x: {
          time: !xFormatRef.current,
          // uPlot 1.6.32 expands a singleton by 1000 days BEFORE this
          // callback. Never trust its min/max; use the actual observations.
          range: () => zoomRef.current ?? extent,
        },
        // An area is read against its baseline: start at zero, with headroom above.
        ...((area || barred) && !compact
          ? { y: { range: (_u: uPlot, min: number, max: number): [number, number] => [Math.min(0, min), max + Math.abs(max) * 0.1 || 1] } }
          : {}),
      },
      bands: stacked && !barred ? stackBands(series, strokes) : undefined,
      hooks: {
        // A zoomable chart only: a chart that does not zoom carries no select hook.
        ...(zoom && !compact ? { setSelect: [
          (u: uPlot) => {
            if (u.select.width < 4) return;
            const min = u.posToVal(u.select.left, "x");
            const max = u.posToVal(u.select.left + u.select.width, "x");
            u.setSelect({ left: 0, top: 0, width: 0, height: 0 }, false);
            if (!(max > min)) return;
            zoomRef.current = [min, max];
            setZoomed(true);
            u.setScale("x", { min, max });
          },
        ] } : {}),
        setCursor: [
          (u: uPlot) => {
            const idx = u.cursor.idx ?? null;
            cursorCallback.current?.(idx);
            if (mirroringRef.current || !hoverable) return;
            const revision = ++selectionRevision.current;
            showSampleRef.current(idx, "pointer");
            // The mouse left, but the keys or a finger hold a sample (a tap is followed by
            // the mouse reported back where it was): put uPlot's crosshair back on it.
            const held = heldRef.current;
            if (idx === null && held && held.via !== "pointer") {
              requestAnimationFrame(() => {
                if (selectionRevision.current === revision && chartRef.current === u) mirrorRef.current(held.index);
              });
            }
          },
        ],
        // Bands go under the series (drawAxes runs before the series
        // paint); markers over them.
        drawAxes: shown.length ? [(u: uPlot) => drawBands(u, shown, palette)] : [],
        draw: [
          ...(markers.length ? [(u: uPlot) => drawMarkers(u, markers, palette)] : []),
          ...(exemplars ? [layoutExemplars] : []),
        ],
        ready: exemplars ? [layoutExemplars] : [],
      },
      axes: compact
        ? [{ show: false }, { show: false }]
        : [
            // Time runs along the bottom with no vertical rules: only the
            // value axis draws its few horizontal guides, and no tick marks.
            {
              stroke: palette.axis,
              font: palette.axisFont,
              grid: { show: false },
              ticks: { show: false },
              ...(xAxisFormatRef.current ? { space: 72, values: (_u: uPlot, splits: number[]) => splits.map((x) => xAxisFormatRef.current!(x)) } : {}),
            },
            {
              stroke: palette.axis,
              font: palette.axisFont,
              grid: { stroke: palette.grid, width: 1 },
              ticks: { show: false },
              size: 64,
              values: (_u, splits) => splits.map((value) => valueText(value, unit)),
            },
          ],
      series: [
        {},
        ...series.map((s, index) => {
          const stroke = strokes[index];
          const solid = solidIndexes.length;
          const bar = barred && !s.dashed;
          return {
            label: s.label,
            stroke: s.dashed ? withAlpha(stroke, 0.7) : stroke,
            width: compact ? 1.25 : 1.5,
            dash: s.dashed ? [4, 3] : s.dotted && !bar ? [1.5, 2.5] : undefined,
            fill: bar ? withAlpha(stroke, s.dotted ? 0.45 : 0.85) : seriesFill(s, index, series, stroke, { area, compact, stacked, solid }),
            ...(bar
              ? { paths: stacked ? barPaths(0, 1, s.values) : barPaths(solidIndexes.indexOf(index), solid, null) }
              : {}),
            // A line cannot show a singleton or an observation surrounded
            // by nulls. Draw just those glyphs, never connect across a gap.
            // A series with under two observations has no line at all: its
            // marker is the whole series, so it is larger and solid.
            // A bar is its own glyph.
            points: bar
              ? { show: false }
              : {
                  show: false,
                  size: presentCount(s.values) < 2 ? (compact ? 5 : 9) : compact ? 4 : 6,
                  fill: stroke,
                  filter: (u: uPlot, seriesIdx: number) => isolatedIndexes(u.data[seriesIdx]),
                },
            spanGaps: false,
          };
        }),
      ],
    };

    let chart: uPlot | null = null;
    try {
      chart = new uPlot(opts, data, host);
      chartRef.current = chart;
    } catch {
      // No 2D context (a headless renderer, a GPU process that died): the
      // caption still carries the numbers, so draw nothing rather than throw.
      if (exemplars) setLayout(NO_LAYOUT);
      return;
    }
    // uPlot fires `ready` once drawn; lay out here too in case a build does not.
    if (exemplars) layoutExemplars(chart);

    const observer = typeof ResizeObserver === "undefined"
      ? null
      : new ResizeObserver(() => {
          const next = Math.max(host.clientWidth, 40);
          if (chart && next !== chart.width) chart.setSize({ width: next, height });
        });
    observer?.observe(host);
    return () => {
      observer?.disconnect();
      chart?.destroy();
      if (chartRef.current === chart) chartRef.current = null;
    };
  }, [data, series, timestamps.length, height, unit, valueText, hoverable, compact, themeVersion, markers, shown, legend, area, stacked, barred, exemplars, extent, calendar, syncKey, linearX, zoom]);

  // Highlight without a rebuild: uPlot dims every other series in place.
  // Re-applied after a rebuild too (a new chart starts unfocused).
  useEffect(() => {
    const chart = chartRef.current;
    if (!chart || compact) return;
    const index = highlight !== null && highlight >= 0 && highlight < series.length ? highlight + 1 : null;
    chart.setSeries(index, { focus: true });
  }, [highlight, series, compact, data, themeVersion, height]);

  useEffect(() => {
    if (exemplars && layout) placedCallback.current?.(layout.dots.map((dot) => dot.index));
  }, [layout, exemplars]);

  const bucket = calendar ? bucketName(calendar.bucketSeconds) : "";
  const calendarNote = calendar ? `${bucket ? `${bucket} buckets` : "Buckets"}: ${calendar.timezone} calendar dates` : "";
  const caption = [describeSeries(series, unit, valueText), describeMarkers(markers), describeBands(shown), calendarNote && `${calendarNote}.`].filter(Boolean).join(" ");
  const sampleSec = hover ? timestamps[hover.index] : undefined;
  const sampleTime = sampleSec === undefined ? "" : xFormat ? xFormat(sampleSec) : formatSampleTime(sampleSec, calendar);
  const rows = useMemo(
    () => (hover ? sampleRows(series, hover.index, unit, (i) => tokenColor(series[i]!.color ?? (series[i]!.tone ? TONE_VAR[series[i]!.tone!] : chartToken(i))), valueText) : []),
    [hover, series, unit, valueText]
  );
  const interactive = hoverable && timestamps.length > 0;

  return (
    <figure
      ref={figureRef}
      className={cn("obs-uplot", (exemplars || zoom) && "relative", className)}
      aria-label={label}
      role="group"
      {...(interactive ? { ...hoverBind, "aria-describedby": `${captionId} ${hintId}` } : {})}
      data-testid="chart-figure"
    >
      <div ref={hostRef} aria-hidden="true" style={{ minHeight: height, ...plotStyle }} onDoubleClick={zoomed ? resetZoom : undefined} />
      {zoomed && (
        <button
          type="button"
          onClick={resetZoom}
          className="absolute right-1 top-0 z-10 rounded-md border border-border bg-surface px-1.5 text-meta text-ink-muted hover:text-ink"
          data-testid="chart-reset-zoom"
        >
          Reset zoom
        </button>
      )}
      {exemplars && layout && layout.dots.length > 0 && (
        <div
          className="pointer-events-none absolute"
          style={{ left: layout.left, top: layout.top, width: layout.width, height: layout.height }}
          data-testid="chart-exemplar-layer"
        >
          {layout.dots.map((dot) => {
            const exemplar = exemplars[dot.index];
            if (!exemplar) return null;
            return (
              <button
                key={dot.index}
                type="button"
                onClick={(event) => {
                  const rect = event.currentTarget.getBoundingClientRect();
                  onExemplarOpen?.(dot.index, { x: rect.left, y: rect.bottom });
                }}
                style={{ left: dot.x, top: dot.y }}
                className={cn(
                  "pointer-events-auto absolute h-2.5 w-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full border border-primary transition-transform hover:scale-125 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                  exemplar.solid ? "bg-primary" : "bg-surface-sunken"
                )}
                aria-label={exemplar.label}
                data-testid="chart-exemplar-dot"
                data-solid={exemplar.solid || undefined}
              />
            );
          })}
        </div>
      )}
      {!compact && calendarNote && (
        <p className="min-w-0 truncate text-xs text-ink-muted" data-testid="chart-bucket-note" aria-hidden="true">
          {calendarNote}
        </p>
      )}
      {!compact && showAnnotationSummary && annotationSummary && (
        <p className="min-w-0 truncate text-xs text-ink-muted" title={`${describeMarkers(markers)} ${describeBands(shown)}`} data-testid="chart-annotations" aria-hidden="true">
          {annotationSummary}
        </p>
      )}
      <figcaption id={captionId} className="sr-only">
        {caption}
      </figcaption>
      {interactive && (
        <>
          <span id={hintId} className="sr-only">
            Left and right arrow keys read each sample.
          </span>
          <p className="sr-only" aria-live="polite" aria-atomic="true" data-testid="chart-sample-live">
            {hover?.via === "keyboard" && sampleTime ? describeSample(sampleTime, rows) : ""}
          </p>
        </>
      )}
      {interactive && hover && sampleTime && <ChartTooltip anchor={hover.anchor} time={sampleTime} rows={rows} />}
    </figure>
  );
}

/**
 * The data columns of a stacked chart: each solid series' running total, in
 * order, so a column's top edge is the sum of it and every solid series before
 * it. Positive and negative values stack apart, up and down from zero (a
 * lifecycle chart's churned users sit below the axis, under the new, retained
 * and resurrected above it), so a negative segment never eats into the
 * positive ones. A null point is a gap in that series (the total carries on
 * without it); a dashed series is left as it is.
 */
export function stackValues(series: readonly ChartSeries[]): (number | null)[][] {
  const length = Math.max(0, ...series.map((s) => s.values.length));
  const up = new Array<number>(length).fill(0);
  const down = new Array<number>(length).fill(0);
  return series.map((s) => {
    if (s.dashed) return s.values;
    return s.values.map((value, i) => {
      if (value === null || !Number.isFinite(value)) return null;
      const running = value < 0 ? down : up;
      running[i] += value;
      return running[i];
    });
  });
}

/** One band per solid series after the first: between its running total and the one below. */
function stackBands(series: readonly ChartSeries[], strokes: readonly string[]): uPlot.Band[] {
  const solid = series.map((s, index) => ({ s, index })).filter(({ s }) => !s.dashed);
  return solid.slice(1).map(({ index }, k) => ({
    // uPlot series are 1-based (0 is x).
    series: [index + 1, solid[k].index + 1] as [number, number],
    fill: withAlpha(strokes[index], STACK_ALPHA),
  }));
}

/**
 * Bars for one series: `slot` of `slots` side by side within each bucket, or,
 * given the series' own values (`own`), a stacked segment from the running
 * total below it (the stacked column minus its own value) up to the column.
 * A bucket is 80% filled by its bars, sized from the narrowest gap between
 * neighbouring buckets, so a missing bucket never widens the others.
 */
export function barPaths(slot: number, slots: number, own: readonly (number | null)[] | null): uPlot.Series.PathBuilder {
  return (u, seriesIdx, idx0, idx1) => {
    const xs = u.data[0] as ArrayLike<number>;
    const ys = u.data[seriesIdx] as ArrayLike<number | null | undefined>;
    const ratio = uPlot.pxRatio || 1;
    let gap = Infinity;
    for (let i = Math.max(idx0, 1); i <= idx1; i++) gap = Math.min(gap, u.valToPos(xs[i], "x", true) - u.valToPos(xs[i - 1], "x", true));
    if (!Number.isFinite(gap) || gap <= 0) gap = (u.bbox?.width ?? 40) / 6;
    const group = Math.max(gap * 0.8, ratio);
    const width = Math.max(group / Math.max(slots, 1) - ratio, ratio);
    const fill = new Path2D();
    for (let i = idx0; i <= idx1; i++) {
      const y = ys[i];
      if (y === null || y === undefined || !Number.isFinite(y)) continue;
      const base = own ? y - (own[i] ?? 0) : 0;
      const x = u.valToPos(xs[i], "x", true) - group / 2 + Math.max(slot, 0) * (group / Math.max(slots, 1));
      const top = u.valToPos(y, "y", true);
      const bottom = u.valToPos(base, "y", true);
      fill.rect(x, Math.min(top, bottom), width, Math.abs(bottom - top));
    }
    return { stroke: fill, fill };
  };
}

const STACK_ALPHA = 0.35;
const OVERLAP_ALPHA = 0.18;

function seriesFill(
  s: ChartSeries,
  index: number,
  all: readonly ChartSeries[],
  stroke: string,
  mode: { area: UPlotChartProps["area"]; compact: boolean; stacked: boolean; solid: number }
): string | undefined {
  if (s.dashed) return undefined;
  if (mode.stacked) {
    // The first solid series fills to the baseline; the rest are bands (stackBands).
    return all.findIndex((candidate) => !candidate.dashed) === index ? withAlpha(stroke, STACK_ALPHA) : undefined;
  }
  if (mode.area === "fill" && !mode.compact) return withAlpha(stroke, mode.solid === 1 ? 0.12 : OVERLAP_ALPHA);
  return mode.compact || mode.solid === 1 ? withAlpha(stroke, 0.12) : undefined;
}

/**
 * Where each exemplar sits on the plot, from the chart's own scales. An
 * exemplar outside the x or y axis is left out: the axis follows the series, so
 * a value above it has no honest position here.
 */
export function placeExemplars(u: Pick<uPlot, "valToPos" | "scales">, exemplars: readonly ChartExemplar[]): PlacedExemplar[] {
  const x = u.scales?.x;
  const y = u.scales?.y;
  if (x?.min == null || x.max == null || y?.min == null || y.max == null) return [];
  const placed: PlacedExemplar[] = [];
  exemplars.forEach((e, index) => {
    if (!Number.isFinite(e.value) || e.timeSec < x.min! || e.timeSec > x.max! || e.value < y.min! || e.value > y.max!) return;
    placed.push({ index, x: u.valToPos(e.timeSec, "x", false), y: u.valToPos(e.value, "y", false) });
  });
  return placed;
}

function layoutOf(u: uPlot, exemplars: readonly ChartExemplar[]): ExemplarLayout {
  if (!u.bbox) return NO_LAYOUT;
  const ratio = uPlot.pxRatio || 1;
  return {
    left: u.bbox.left / ratio,
    top: u.bbox.top / ratio,
    width: u.bbox.width / ratio,
    height: u.bbox.height / ratio,
    dots: placeExemplars(u, exemplars),
  };
}

/**
 * The x axis. With the window the caller asked for, that window: a bucket sits
 * where it falls in it, so one bucket of a day panel is one dot in a week, not
 * a chart sized around itself. A bucket is labelled by its start, which can
 * precede the window's (a calendar day that began before it did), so the axis
 * reaches back to the first one, and out to a marker or bucket past the end.
 *
 * Without a window, bounds come from observations, never uPlot's pre-expanded
 * singleton range. With no second timestamp there is no known bucket cadence:
 * use a one-minute viewport centered on the observation, not a fabricated
 * daily history. Markers have already been filtered to the observed bucket span.
 */
export function timeExtent(
  timestamps: readonly number[],
  markers: readonly ChartMarker[] = [],
  window?: { startSec: number; endSec: number }
): [number, number] {
  const first = timestamps[0];
  const last = timestamps[timestamps.length - 1];
  if (!Number.isFinite(first) || !Number.isFinite(last)) return window ? [window.startSec, window.endSec] : [0, 60];
  const min = Math.min(first, ...markers.map((m) => m.timeSec), ...(window ? [window.startSec] : []));
  const max = Math.max(last, ...markers.map((m) => m.timeSec), ...(window ? [window.endSec] : []));
  return min === max ? [min - 30, max + 30] : [min, max];
}

function isPresent(value: number | null | undefined): value is number {
  return value !== null && value !== undefined && Number.isFinite(value);
}

function presentCount(values: ArrayLike<number | null | undefined>): number {
  let n = 0;
  for (let i = 0; i < values.length; i++) if (values[i] != null && Number.isFinite(values[i])) n++;
  return n;
}

/** "1-day", "6-hour": how a bucket is named; empty when unknown. */
export function bucketName(seconds: number | undefined): string {
  if (!seconds || seconds <= 0) return "";
  if (seconds % 86_400 === 0) return `${seconds / 86_400}-day`;
  if (seconds % 3_600 === 0) return `${seconds / 3_600}-hour`;
  if (seconds % 60 === 0) return `${seconds / 60}-minute`;
  return `${seconds}-second`;
}

/** Only observations with no adjacent measured neighbour need a glyph. */
export function isolatedIndexes(values: ArrayLike<number | null | undefined>): number[] {
  const present = (i: number) => values[i] != null && Number.isFinite(values[i]);
  const indexes: number[] = [];
  for (let i = 0; i < values.length; i++) {
    if (present(i) && !present(i - 1) && !present(i + 1)) indexes.push(i);
  }
  return indexes;
}

/** "Requests: latest 12/s, between 3/s and 40/s. Errors: no data." */
export function describeSeries(
  series: ChartSeries[],
  unit: ValueUnit | undefined,
  format: (value: number | null, unit: ValueUnit | undefined) => string = formatValue
): string {
  return series
    .map((s) => {
      const present = s.values.filter((value): value is number => value !== null && Number.isFinite(value));
      if (present.length === 0) return `${s.label}: no data.`;
      const latest = present[present.length - 1];
      const min = Math.min(...present);
      const max = Math.max(...present);
      return `${s.label}: latest ${format(latest, unit)}, between ${format(min, unit)} and ${format(max, unit)}.`;
    })
    .join(" ");
}

/**
 * The markers inside the chart's time span, oldest first. A bucket's timestamp
 * is its start, so the span runs one bucket past the last one: a marker in the
 * newest bucket belongs on the chart.
 *
 * ONE MARKER PER LABEL: a version promoted twice in the window (re-promoted,
 * or rolled back to) is drawn at its latest landing, not listed twice.
 */
export function visibleMarkers(markers: readonly ChartMarker[], timestamps: number[]): ChartMarker[] {
  if (timestamps.length === 0) return [];
  const first = timestamps[0];
  const last = timestamps[timestamps.length - 1];
  const step = timestamps.length > 1 ? timestamps[1] - timestamps[0] : 0;
  const latest = new Map<string, ChartMarker>();
  for (const m of markers) {
    if (m.timeSec < first || m.timeSec > last + step) continue;
    const seen = latest.get(m.label);
    if (!seen || m.timeSec > seen.timeSec) latest.set(m.label, m);
  }
  return [...latest.values()].sort((a, b) => a.timeSec - b.timeSec);
}

/** "Marked: v1.8.2 at 14:05." */
export function describeMarkers(markers: readonly ChartMarker[]): string {
  if (markers.length === 0) return "";
  const at = (sec: number) => new Date(sec * 1000).toLocaleString(undefined, { hour: "2-digit", minute: "2-digit", month: "short", day: "numeric" });
  return `Marked: ${markers.map((m) => `${m.description ?? m.label} at ${at(m.timeSec)}`).join("; ")}.`;
}

/** The bands overlapping the chart's span, clipped to it, oldest first. */
export function visibleBands(bands: readonly ChartBand[], timestamps: number[]): ChartBand[] {
  if (timestamps.length === 0 || bands.length === 0) return [];
  const first = timestamps[0];
  const step = timestamps.length > 1 ? timestamps[1] - timestamps[0] : 0;
  const last = timestamps[timestamps.length - 1] + step;
  return bands
    .filter((band) => band.endSec >= first && band.startSec <= last)
    .map((band) => ({ ...band, startSec: Math.max(band.startSec, first), endSec: Math.min(band.endSec, last) }))
    .sort((a, b) => a.startSec - b.startSec);
}

/** "Shaded: HighErrorRate firing from 14:05 to 14:16." */
export function describeBands(bands: readonly ChartBand[]): string {
  if (bands.length === 0) return "";
  const at = (sec: number) => new Date(sec * 1000).toLocaleString(undefined, { hour: "2-digit", minute: "2-digit", month: "short", day: "numeric" });
  return `Shaded: ${bands.map((b) => `${b.label} from ${at(b.startSec)} to ${at(b.endSec)}`).join("; ")}.`;
}

function drawBands(u: uPlot, bands: readonly ChartBand[], palette: Palette) {
  const { ctx } = u;
  const { top, height } = u.bbox;
  const ratio = typeof window === "undefined" ? 1 : window.devicePixelRatio || 1;
  ctx.save();
  for (const band of bands) {
    const x0 = u.valToPos(band.startSec, "x", true);
    const x1 = Math.max(u.valToPos(band.endSec, "x", true), x0 + 2 * ratio);
    const color = palette.tones[band.tone ?? "destructive"];
    ctx.fillStyle = withAlpha(color, 0.1);
    ctx.fillRect(x0, top, x1 - x0, height);
    ctx.fillStyle = withAlpha(color, 0.55);
    ctx.fillRect(x0, top, x1 - x0, 2 * ratio);
  }
  ctx.restore();
}

function drawMarkers(u: uPlot, markers: readonly ChartMarker[], palette: Palette) {
  const { ctx } = u;
  const { top, height } = u.bbox;
  const ratio = typeof window === "undefined" ? 1 : window.devicePixelRatio || 1;
  ctx.save();
  for (const marker of markers) {
    const x = Math.round(u.valToPos(marker.timeSec, "x", true));
    const color = marker.tone ? palette.tones[marker.tone] : palette.axis;
    ctx.strokeStyle = color;
    ctx.fillStyle = color;
    ctx.lineWidth = ratio;
    ctx.setLineDash([4 * ratio, 3 * ratio]);
    ctx.beginPath();
    ctx.moveTo(x, top);
    ctx.lineTo(x, top + height);
    ctx.stroke();
  }
  ctx.restore();
}

interface Palette {
  tones: Record<ChartTone, string>;
  axis: string;
  /**
   * The axis labels' canvas font: text-meta in the app's typeface, the bottom
   * rung of the chart's type ladder (uplot-theme.css). uPlot's default is 12px
   * system-ui, as loud as the legend and the panel title. Read from the DOM so
   * it follows the Appearance font-size and font-family preferences.
   */
  axisFont: string;
  grid: string;
  /** A palette token (`--chart-3`) as a colour the canvas can paint. */
  resolve: (token: string) => string;
}

function readPalette(): Palette {
  const style = getComputedStyle(document.documentElement);
  const token = (name: string, fallback: string) => {
    const raw = style.getPropertyValue(name).trim();
    return raw ? `hsl(${raw})` : fallback;
  };
  const tones = Object.fromEntries(
    (Object.keys(TONE_VAR) as ChartTone[]).map((tone) => [tone, token(TONE_VAR[tone], "rgb(100, 116, 139)")])
  ) as Record<ChartTone, string>;
  return {
    tones,
    axis: token("--muted-foreground", "rgb(100, 116, 139)"),
    axisFont: axisFont(),
    grid: withAlpha(token("--border", "rgb(203, 213, 225)"), 0.35),
    resolve: (name: string) => token(name, "rgb(100, 116, 139)"),
  };
}

/** text-meta (0.8125rem, tailwind.config.js) at the root size, in the body's typeface. */
const AXIS_FONT_REM = 0.8125;

function axisFont(): string {
  const root = parseFloat(getComputedStyle(document.documentElement).fontSize) || 14;
  const family = getComputedStyle(document.body).fontFamily || "system-ui, sans-serif";
  // Whole pixels: uPlot reads the size with /(\d+)px/, so "12.2px" parses as
  // 2px and the time axis stacks its date line on top of its hour line.
  return `${Math.round(root * AXIS_FONT_REM)}px ${family}`;
}

/** `hsl(217 91% 60%)` → `hsl(217 91% 60% / 0.12)`. Anything else passes through. */
function withAlpha(color: string, alpha: number): string {
  return color.startsWith("hsl(") && !color.includes("/") ? color.replace(/\)$/, ` / ${alpha})`) : color;
}

/** Bumps when the colour scheme, light/dark mode or font preference changes, so canvases redraw in the new palette and axis font. */
function useThemeVersion(): number {
  const [version, setVersion] = useState(0);
  useEffect(() => {
    if (typeof MutationObserver === "undefined") return;
    const observer = new MutationObserver(() => setVersion((v) => v + 1));
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "data-color-scheme", "data-font", "style"] });
    return () => observer.disconnect();
  }, []);
  return version;
}
