// Copyright (c) 2026 Reliant Labs

/** GTM › Settings: one section per row of GTM_SETTINGS_SECTIONS, so a new section is one more row; Approvals is one, with its own page. */

import { create } from "@bufbuild/protobuf";
import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { GtmAutoRuleKind, GtmAutoRuleSchema } from "@/gen/reliant/v1/gtm_pb";

import { renderGtm } from "../../shared/__tests__/gtmHarness";
import { GTM_SETTINGS_SECTIONS, GtmSettingsView } from "../SettingsPage";

afterEach(() => cleanup());

const rule = (name: string, enabled: boolean) => create(GtmAutoRuleSchema, { id: name, name, enabled, kind: GtmAutoRuleKind.ITEM_APPROVE });
const reads = (paused = false) => ({
  "GtmService.GetApprovalSettings": { response: { paused, hourlyCap: 5, dailyCap: 20, rules: [rule("Posts", true), rule("Blog", false)] } },
});

describe("GtmSettingsView", () => {
  it("draws each section with its title, purpose and body", async () => {
    renderGtm(<GtmSettingsView sections={[...GTM_SETTINGS_SECTIONS, { id: "extra", title: "Extra", description: "More.", body: () => <p>more here</p> }]} />, reads(), { path: "/gtm/settings" });
    const setup = await screen.findByTestId("gtm-settings-setup");
    expect(within(setup).getByRole("link", { name: "Channels" })).toHaveAttribute("href", "/gtm/channels");
    expect(within(setup).getByRole("link", { name: "Voice" })).toHaveAttribute("href", "/gtm/voice");
    expect(within(screen.getByTestId("gtm-settings-extra")).getByText("more here")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Approvals" })).toBeInTheDocument();
  });

  it("sums up Approvals (rules on, the kill switch, the caps) and opens its page", async () => {
    renderGtm(<GtmSettingsView sections={GTM_SETTINGS_SECTIONS} />, reads(true), { path: "/gtm/settings" });
    const approvals = await screen.findByTestId("gtm-settings-approvals");
    expect(await within(approvals).findByText("1 of 2 rules on, all paused. At most 5 auto-sends an hour and 20 a day.")).toBeInTheDocument();
    expect(within(approvals).getByRole("link", { name: "Open Approvals" })).toHaveAttribute("href", "/gtm/settings/approvals");
  });
});
