// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Positioning & facts › Recorded metrics over GtmService (a mock
 * transport): the values with their period, unit and source, an agent's
 * badged with its chat; recording one as a person; verifying and retiring,
 * a person's acts on the revision on screen.
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmMetricSnapshotSchema, GtmMetricSnapshotStatus, type UpsertMetricSnapshotRequest } from "@/gen/reliant/v1/gtm_metrics_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { formatMetricValue, formatPeriod, MetricsSection } from "../MetricsSection";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn() } }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const agents = create(GtmMetricSnapshotSchema, {
  id: "m-1", orgId: TEST_ORG, metricKey: "mau", periodStart: "2026-11-01", periodEnd: "2026-11-30", value: 1240, unit: "users",
  source: "PostHog export, 2026-12-02", status: GtmMetricSnapshotStatus.UNVERIFIED, recordedByKind: GtmActorKind.AGENT, recordedChatId: "chat-9", revision: 2,
});
const persons = create(GtmMetricSnapshotSchema, {
  id: "m-2", orgId: TEST_ORG, metricKey: "revenue_usd", periodStart: "2026-11-01", periodEnd: "2026-11-30", value: 4200.5, unit: "USD",
  source: "Stripe", status: GtmMetricSnapshotStatus.VERIFIED, recordedByKind: GtmActorKind.PERSON, verifiedBy: "Ada", revision: 1,
});

describe("MetricsSection", () => {
  it("formats a value and a period", () => {
    expect(formatMetricValue({ value: 1240, unit: "users" })).toBe("1,240 users");
    expect(formatMetricValue({ value: 3.25, unit: "%" })).toBe("3.25%");
    expect(formatMetricValue({ value: 7, unit: "" })).toBe("7");
    expect(formatPeriod({ periodStart: "2026-11-01", periodEnd: "2026-11-30" })).toBe("2026-11-01 – 2026-11-30");
    expect(formatPeriod({ periodStart: "2026-11-01", periodEnd: "2026-11-01" })).toBe("2026-11-01");
  });

  it("lists the values, an agent's badged with its chat, and verifies one on its revision", async () => {
    const upsert = vi.fn((input: unknown) => {
      const req = input as UpsertMetricSnapshotRequest;
      return { snapshot: { ...agents, status: req.status } };
    });
    renderGtm(<MetricsSection />, { "GtmService.ListMetricSnapshots": { response: { snapshots: [agents, persons] } }, "GtmService.UpsertMetricSnapshot": upsert }, { path: "/gtm/positioning" });
    expect(await screen.findByText("1,240 users")).toBeInTheDocument();
    expect(screen.getByText("4,200.5 USD")).toBeInTheDocument();
    const badge = screen.getByTestId("gtm-metric-recorded-by-agent");
    expect(within(badge).getByRole("link", { name: "the chat" })).toHaveAttribute("href", expect.stringContaining("chat-9"));
    // Only the unverified value can be verified; both can be retired.
    expect(screen.getAllByRole("button", { name: /^Verify:/ })).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: /^Retire:/ })).toHaveLength(2);

    fireEvent.click(screen.getByRole("button", { name: "Verify: mau 2026-11-01 – 2026-11-30" }));
    fireEvent.click(await screen.findByRole("button", { name: "Mark verified" }));
    await waitFor(() => expect(upsert).toHaveBeenCalledTimes(1));
    expect(upsert.mock.calls[0][0]).toMatchObject({ orgId: TEST_ORG, id: "m-1", expectedRevision: 2, status: GtmMetricSnapshotStatus.VERIFIED });
  });

  it("records a value as the person", async () => {
    const upsert = vi.fn((_input: unknown) => ({ snapshot: persons, created: true }));
    renderGtm(<MetricsSection />, { "GtmService.ListMetricSnapshots": { response: { snapshots: [] } }, "GtmService.UpsertMetricSnapshot": upsert }, { path: "/gtm/positioning" });
    expect(await screen.findByText(/No metrics recorded/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Record a value" }));
    const dialog = await screen.findByTestId("gtm-record-metric");
    const record = screen.getByRole("button", { name: "Record" });
    expect(record).toBeDisabled();
    fireEvent.change(within(dialog).getByLabelText(/^Metric/), { target: { value: "signups" } });
    fireEvent.change(within(dialog).getByLabelText("From"), { target: { value: "2026-11-01" } });
    fireEvent.change(within(dialog).getByLabelText("To (included)"), { target: { value: "2026-11-30" } });
    fireEvent.change(within(dialog).getByLabelText("Value"), { target: { value: "38" } });
    fireEvent.change(within(dialog).getByLabelText("Source"), { target: { value: "Supabase auth table" } });
    expect(record).toBeEnabled();
    fireEvent.click(record);
    await waitFor(() => expect(upsert).toHaveBeenCalledTimes(1));
    expect(upsert.mock.calls[0][0]).toMatchObject({ orgId: TEST_ORG, metricKey: "signups", periodStart: "2026-11-01", periodEnd: "2026-11-30", value: 38, source: "Supabase auth table" });
  });
});
