// Copyright (c) 2026 Reliant Labs

/**
 * The item drawer's link tagging: nothing until the org tags links; then how
 * many links are tagged, or why none are, and the item's own Auto / Off
 * switch, written on the revision on screen.
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmLinkSettingsSchema, GtmSettingsSchema } from "@/gen/reliant/v1/gtm_crm_pb";
import { GtmItemFormat, GtmItemSchema, GtmItemStatus, GtmUtmTagging } from "@/gen/reliant/v1/gtm_pb";

import { ItemLinks } from "../ItemDialog";
import { renderGtm, TEST_ORG } from "./gtmHarness";

afterEach(() => cleanup());

const item = create(GtmItemSchema, {
  id: "item-1",
  orgId: TEST_ORG,
  format: GtmItemFormat.SHORT_POST,
  title: "Post",
  status: GtmItemStatus.REVIEW,
  revision: 4,
  utmTagging: GtmUtmTagging.AUTO,
  taggedLinks: 2,
});

const settings = (taggingEnabled: boolean) => ({
  "GtmService.GetGtmSettings": { response: { settings: create(GtmSettingsSchema, { orgId: TEST_ORG, links: create(GtmLinkSettingsSchema, { taggingEnabled }) }) } },
});

describe("ItemLinks", () => {
  it("shows nothing while the org does not tag links", async () => {
    const { container } = renderGtm(<ItemLinks item={item} />, settings(false));
    await new Promise((r) => setTimeout(r, 0));
    expect(container.querySelector("[data-testid=gtm-item-links]")).toBeNull();
  });

  it("counts the tagged links and turns tagging off on the revision on screen", async () => {
    const update = vi.fn(() => ({ item: { ...item, utmTagging: GtmUtmTagging.OFF, revision: 5 } }));
    renderGtm(<ItemLinks item={item} />, { ...settings(true), "GtmService.UpdateItem": update });
    expect(await screen.findByTestId("gtm-item-links-summary")).toHaveTextContent("2 links to your sites tagged with utm_* parameters.");
    fireEvent.click(screen.getByRole("switch", { name: /Tag links/ }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "item-1", expectedRevision: 4, utmTagging: GtmUtmTagging.OFF }));
  });

  it("says why no link is tagged", async () => {
    const skipped = create(GtmItemSchema, { ...item, taggedLinks: 0, linkNote: "links on this channel are not tagged (GTM settings, Links)" });
    renderGtm(<ItemLinks item={skipped} />, settings(true));
    expect(await screen.findByTestId("gtm-item-links-summary")).toHaveTextContent("Links on this channel are not tagged (GTM settings, Links).");
  });
});
