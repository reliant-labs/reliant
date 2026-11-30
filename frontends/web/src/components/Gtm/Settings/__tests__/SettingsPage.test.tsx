// Copyright (c) 2026 Reliant Labs

/** GTM › Settings: one section per row of GTM_SETTINGS_SECTIONS, so a new section (Approvals) is one more row. */

import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { renderGtm } from "../../shared/__tests__/gtmHarness";
import { GTM_SETTINGS_SECTIONS, GtmSettingsView } from "../SettingsPage";

afterEach(() => cleanup());

describe("GtmSettingsView", () => {
  it("draws each section with its title, purpose and body", async () => {
    renderGtm(<GtmSettingsView sections={[...GTM_SETTINGS_SECTIONS, { id: "approvals", title: "Approvals", description: "Rules.", body: () => <p>rules here</p> }]} />, {}, { path: "/gtm/settings" });
    const setup = await screen.findByTestId("gtm-settings-setup");
    expect(within(setup).getByRole("link", { name: "Channels" })).toHaveAttribute("href", "/gtm/channels");
    expect(within(screen.getByTestId("gtm-settings-approvals")).getByText("rules here")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Approvals" })).toBeInTheDocument();
  });
});
