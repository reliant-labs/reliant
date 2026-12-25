// Copyright (c) 2025 Reliant Labs

import { describe, expect, it, vi } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import {
  CatalogEntryKind,
  CatalogEntrySummarySchema,
  CatalogIntegrationSchema,
  SearchCatalogResponseSchema,
} from "@/gen/reliant/v1/catalog_pb";
import { renderWithQuery } from "@/test/renderWithQuery";

const integration = create(CatalogIntegrationSchema, { id: "reliant_cloud", displayName: "Reliant Cloud" });
const type = (event: string, displayName: string) =>
  create(CatalogEntrySummarySchema, { ref: `reliant_cloud/${event}@1`, kind: CatalogEntryKind.TRIGGER, id: event, displayName, summary: `${displayName}.`, integration, events: [event] });
const searchCatalog = vi.fn(async () =>
  create(SearchCatalogResponseSchema, {
    entries: [
      type("release.cut", "Release: cut"),
      type("release.promoted", "Release: promoted"),
      type("release.health_verdict", "Release: health verdict"),
      type("issue.new", "Issue: new"),
      type("issue.regressed", "Issue: regressed"),
    ],
  }),
);
setTransport(mockTransport({ "CatalogService.SearchCatalog": () => searchCatalog() }));

import { PlatformEventPicker } from "../PlatformEventPicker";

describe("the platform event picker", () => {
  it("lists every platform event type grouped by family, the selected ones pressed", async () => {
    renderWithQuery(<PlatformEventPicker integration="reliant_cloud" selected={["release.*"]} onChange={vi.fn()} />);
    const picker = await screen.findByTestId("platform-event-picker");
    expect(within(picker).getByText(/3 selected/)).toBeInTheDocument();
    const releases = within(picker).getByRole("group", { name: "Releases" });
    expect(within(releases).getByRole("button", { name: "Release: cut" })).toHaveAttribute("aria-pressed", "true");
    const health = within(picker).getByRole("group", { name: "Health" });
    // release.* selects the health verdict too, shown in its own family.
    expect(within(health).getByRole("button", { name: "Release: health verdict" })).toHaveAttribute("aria-pressed", "true");
    const issues = within(picker).getByRole("group", { name: "Issues & alerts" });
    expect(within(issues).getByRole("button", { name: "Issue: new" })).toHaveAttribute("aria-pressed", "false");
  });

  it("toggles one type, keeping the rest of a wildcard on", async () => {
    const onChange = vi.fn();
    renderWithQuery(<PlatformEventPicker integration="reliant_cloud" selected={["release.*"]} onChange={onChange} />);
    const releases = await screen.findByRole("group", { name: "Releases" });
    await userEvent.click(within(releases).getByRole("button", { name: "Release: cut" }));
    // The wildcard also selected the health verdict, whose group is Health.
    expect(onChange).toHaveBeenLastCalledWith(["release.promoted", "release.health_verdict"]);
  });

  it("turns a whole family on with its group's All", async () => {
    const onChange = vi.fn();
    renderWithQuery(<PlatformEventPicker integration="reliant_cloud" selected={[]} onChange={onChange} />);
    await userEvent.click(await screen.findByRole("button", { name: "Select all Issues & alerts" }));
    expect(onChange).toHaveBeenLastCalledWith(["issue.new", "issue.regressed"]);
  });

  it("finds an event by words once there are many", async () => {
    const user = userEvent.setup();
    const many = ["release.cut", "release.promoted", "release.rolled_back", "release.health_verdict", "gate.recorded", "deploy.failed", "issue.new", "issue.regressed", "alert.firing"];
    searchCatalog.mockResolvedValueOnce(create(SearchCatalogResponseSchema, { entries: many.map((event) => type(event, event)) }));
    renderWithQuery(<PlatformEventPicker integration="reliant_cloud" selected={[]} onChange={vi.fn()} />);
    await user.type(await screen.findByLabelText("Find an event"), "verdict");
    expect(screen.getByRole("button", { name: "release.health_verdict" })).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Issues & alerts" })).not.toBeInTheDocument();
  });
});
