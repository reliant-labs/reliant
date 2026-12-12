// Copyright (c) 2026 Reliant Labs

/** GTM › Settings › Events: the preferences saved at the settings revision, and the feeds. */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmSettingsSchema, type UpdateGtmEventPreferencesRequest } from "@/gen/reliant/v1/gtm_crm_pb";
import { GtmEventPreferencesSchema, GtmEventSourceKind, GtmEventSourceSchema, type UpsertEventSourceRequest } from "@/gen/reliant/v1/gtm_events_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { EventSettingsBody, splitList } from "../EventSettings";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn() } }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const settings = create(GtmSettingsSchema, {
  orgId: TEST_ORG,
  revision: 4,
  eventPreferences: create(GtmEventPreferencesSchema, { homeLabel: "Miami, FL", homeCities: ["Miami"], topics: ["devops"] }),
});
const seeded = create(GtmEventSourceSchema, { id: "src-1", kind: GtmEventSourceKind.CONFS_TECH, url: "https://raw.example/devops.json", label: "confs.tech devops", enabled: true, seeded: true, revision: 1 });
const luma = create(GtmEventSourceSchema, { id: "src-2", kind: GtmEventSourceKind.ICAL, url: "https://lu.ma/miami.ics", label: "Luma Miami", enabled: true, revision: 2, lastError: "HTTP 503" });

const reads = (extra: Record<string, unknown> = {}) => ({
  "GtmService.GetGtmSettings": { response: { settings } },
  "GtmService.ListEventSources": { response: { sources: [seeded, luma] } },
  ...extra,
});

describe("splitList", () => {
  it("splits on lines and commas, trimmed, blanks dropped", () => {
    expect(splitList(" Miami,\nMiami Beach\n\n, Doral ")).toEqual(["Miami", "Miami Beach", "Doral"]);
    expect(splitList("AWS re:Invent, Las Vegas\nKubeCon", { commas: false })).toEqual(["AWS re:Invent, Las Vegas", "KubeCon"]);
  });
});

describe("EventSettingsBody", () => {
  it("saves the preferences at the settings revision read", async () => {
    const update = vi.fn(() => ({ settings }));
    renderGtm(<EventSettingsBody />, reads({ "GtmService.UpdateGtmEventPreferences": update }), { path: "/gtm/settings" });
    const form = await screen.findByTestId("gtm-event-preferences");
    expect(await within(form).findByDisplayValue("Miami, FL")).toBeInTheDocument();
    fireEvent.change(within(form).getByPlaceholderText(/Miami Beach/), { target: { value: "Miami\nMiami Beach, Doral" } });
    fireEvent.change(within(form).getByPlaceholderText(/KubeCon NA/), { target: { value: "KubeCon NA\nAWS re:Invent" } });
    fireEvent.change(within(form).getByPlaceholderText("25.76"), { target: { value: "25.76" } });
    fireEvent.change(within(form).getByPlaceholderText("-80.19"), { target: { value: "-80.19" } });
    fireEvent.change(within(form).getByPlaceholderText("50"), { target: { value: "40" } });
    fireEvent.click(within(form).getByRole("button", { name: "Save preferences" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    const req = (update.mock.calls[0] as unknown[])[0] as UpdateGtmEventPreferencesRequest;
    expect(req.expectedRevision).toBe(4);
    expect(req.preferences).toMatchObject({
      homeLabel: "Miami, FL",
      homeCities: ["Miami", "Miami Beach", "Doral"],
      homeLatitude: 25.76,
      homeLongitude: -80.19,
      homeRadiusKm: 40,
      flagships: ["KubeCon NA", "AWS re:Invent"],
      topics: ["devops"],
    });
  });

  it("refuses a centre with only one coordinate", async () => {
    renderGtm(<EventSettingsBody />, reads(), { path: "/gtm/settings" });
    const form = await screen.findByTestId("gtm-event-preferences");
    await within(form).findByDisplayValue("Miami, FL");
    fireEvent.change(within(form).getByPlaceholderText("25.76"), { target: { value: "25.76" } });
    expect(within(form).getByRole("button", { name: "Save preferences" })).toBeDisabled();
    expect(within(form).getByText(/both a latitude and a longitude/)).toBeInTheDocument();
  });

  it("lists the feeds with their errors, deletes only what a person added, and adds an https feed", async () => {
    const upsert = vi.fn(() => ({ source: luma }));
    renderGtm(<EventSettingsBody />, reads({ "GtmService.UpsertEventSource": upsert }), { path: "/gtm/settings" });
    const feeds = await screen.findByTestId("gtm-event-sources");
    const seededRow = await within(feeds).findByTestId("gtm-event-source-src-1");
    expect(within(seededRow).getByText(/disable it or change the topics/)).toBeInTheDocument();
    expect(within(seededRow).queryByRole("button", { name: /Delete/ })).not.toBeInTheDocument();
    const lumaRow = within(feeds).getByTestId("gtm-event-source-src-2");
    expect(within(lumaRow).getByText("Last read failed: HTTP 503")).toBeInTheDocument();
    expect(within(lumaRow).getByRole("button", { name: "Delete Luma Miami" })).toBeInTheDocument();

    fireEvent.click(within(feeds).getByRole("button", { name: "Add feed" }));
    const add = within(feeds).getByTestId("gtm-event-add-feed");
    expect(within(add).getByText(/Feeds you add are yours to check the terms of \(e\.g\. Luma, Meetup\)/)).toBeInTheDocument();
    const submit = within(add).getByRole("button", { name: "Add" });
    fireEvent.change(within(add).getByPlaceholderText("https://…"), { target: { value: "http://insecure.example/feed" } });
    expect(submit).toBeDisabled();
    fireEvent.change(within(add).getByPlaceholderText("https://…"), { target: { value: "https://www.meetup.com/acme/events/ical/" } });
    fireEvent.change(within(add).getByPlaceholderText("Luma Miami"), { target: { value: "Acme meetup" } });
    fireEvent.click(submit);
    await waitFor(() => expect(upsert).toHaveBeenCalled());
    expect((upsert.mock.calls[0] as unknown[])[0] as UpsertEventSourceRequest).toMatchObject({
      expectedRevision: 0,
      kind: GtmEventSourceKind.ICAL,
      url: "https://www.meetup.com/acme/events/ical/",
      label: "Acme meetup",
      enabled: true,
    });
  });
});
