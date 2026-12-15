// Copyright (c) 2026 Reliant Labs

/**
 * The timeline beside a replay marks what the recording covers: a recording
 * starts only on a page load sampled for replay, so a session's earlier lines
 * are not in it. Those lines do not seek, and a divider says where the
 * recording starts — and ends, once all of it has arrived.
 */

import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";

import type { TimelineEntry } from "@/services/controlPlane/observability/rumTypes";

import { SessionTimeline, type SessionTimelineProps } from "../SessionTimeline";

const T = Date.UTC(2026, 9, 24, 12);

const entry = (at: number, kind: TimelineEntry["kind"] = "click"): TimelineEntry => ({
  timeMs: T + at,
  kind,
  name: kind === "navigation" ? "documentLoad" : "click",
  path: "/",
  method: "",
  status: 0,
  selector: "",
  element: "BUTTON",
  errorType: "",
  message: "",
  fingerprint: "",
  issueId: "",
  traceId: "",
  spanId: "",
  durationMs: 0,
  props: {},
  service: "shop-web",
});

function renderTimeline(props: Partial<SessionTimelineProps>) {
  render(
    <SessionTimeline
      entries={[entry(0, "navigation"), entry(60_000), entry(100_000), entry(100_400), entry(200_000)]}
      startMs={T}
      currentMs={null}
      hasMore={false}
      loadingMore={false}
      onLoadMore={() => {}}
      onSeek={vi.fn()}
      onIssue={() => {}}
      onTrace={() => {}}
      {...props}
    />
  );
  return screen.getByRole("list", { name: "Session timeline" });
}

const rowsOf = (list: HTMLElement) => within(list).getAllByRole("listitem").map((li) => li.getAttribute("data-testid"));

describe("the timeline beside a recording", () => {
  it("marks where a late recording starts and ends, and seeks only inside it", () => {
    const list = renderTimeline({ recorded: { startMs: T + 99_000, endMs: T + 100_500, complete: true } });
    expect(rowsOf(list)).toEqual([
      "session-entry-navigation",
      "session-entry-click",
      "session-timeline-recording-start",
      "session-entry-click",
      "session-entry-click",
      "session-timeline-recording-end",
      "session-entry-click",
    ]);
    expect(screen.getByTestId("session-timeline-recording-start")).toHaveTextContent("1:39Recording starts");
    const rows = within(list)
      .getAllByRole("listitem")
      .filter((li) => li.getAttribute("data-testid")?.startsWith("session-entry-"));
    expect(rows.map((row) => row.getAttribute("data-recorded"))).toEqual(["false", "false", null, null, "false"]);
    expect(rows.map((row) => !!within(row).queryByTestId("session-entry-seek"))).toEqual([false, false, true, true, false]);
  });

  it("draws no end while the recording is still arriving", () => {
    const list = renderTimeline({ recorded: { startMs: T + 99_000, endMs: T + 100_500, complete: false } });
    expect(screen.queryByTestId("session-timeline-recording-end")).not.toBeInTheDocument();
    expect(within(list).getAllByTestId("session-entry-seek")).toHaveLength(3);
  });

  it("draws no divider for a recording that covers the session from its first line", () => {
    renderTimeline({ recorded: { startMs: T, endMs: T + 200_000, complete: true } });
    expect(screen.queryByTestId(/^session-timeline-recording-/)).not.toBeInTheDocument();
    expect(screen.getAllByTestId("session-entry-seek")).toHaveLength(5);
  });

  it("puts the start last when every line precedes the recording", () => {
    const list = renderTimeline({ recorded: { startMs: T + 300_000, endMs: T + 300_500, complete: true } });
    expect(rowsOf(list).at(-1)).toBe("session-timeline-recording-start");
    expect(screen.queryByTestId("session-entry-seek")).not.toBeInTheDocument();
  });

  it("is unchanged before the player knows the recording", () => {
    renderTimeline({ recorded: null });
    expect(screen.queryByTestId(/^session-timeline-recording-/)).not.toBeInTheDocument();
    expect(screen.getAllByTestId("session-entry-seek")).toHaveLength(5);
  });
});
