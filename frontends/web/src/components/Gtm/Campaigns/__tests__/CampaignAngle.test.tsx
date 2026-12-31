// Copyright (c) 2026 Reliant Labs

/** A campaign's messaging angle: only active ones to pick, "None", the pick's own revision, a conflict that keeps the choice, and what a draft or archived pick means. */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmCampaignSchema, GtmCampaignStatus } from "@/gen/reliant/v1/gtm_pb";
import { GtmAngleSchema, GtmAngleStatus, type GtmAngle, type SetCampaignDefaultAngleRequest } from "@/gen/reliant/v1/gtm_voice_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { anglePickNote, CampaignAngle } from "../CampaignAngle";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn() } }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const campaign = create(GtmCampaignSchema, { id: "cmp-1", orgId: TEST_ORG, name: "Launch", status: GtmCampaignStatus.ACTIVE, revision: 9 });
const angle = (id: string, name: string, status: GtmAngleStatus) => create(GtmAngleSchema, { id, orgId: TEST_ORG, key: id, name, status, revision: 1 });
const small = angle("a-1", "Small batch", GtmAngleStatus.ACTIVE);
const gifts = angle("a-2", "Gifts", GtmAngleStatus.ACTIVE);
const draft = angle("a-3", "Roast date", GtmAngleStatus.DRAFT);
const old = angle("a-4", "Old news", GtmAngleStatus.ARCHIVED);

function world(pick: { angle?: GtmAngle; revision: number }) {
  const w = { pick };
  const handlers = {
    "GtmService.ListAngles": { response: { angles: [small, gifts, draft, old] } },
    "GtmService.GetCampaignDefaultAngle": () => ({ campaignId: "cmp-1", ...w.pick }),
  };
  return { w, handlers };
}
const picker = () => screen.findByRole("combobox", { name: "Messaging angle" });

describe("CampaignAngle", () => {
  it("offers None and the active angles, and links to Voice", async () => {
    renderGtm(<CampaignAngle campaign={campaign} />, world({ revision: 0 }).handlers);
    expect(within(await picker()).getAllByRole("option").map((o) => o.textContent)).toEqual(["None", "Small batch", "Gifts"]);
    expect(await picker()).toHaveValue("");
    expect(screen.getByRole("link", { name: "Voice" })).toHaveAttribute("href", "/gtm/voice");
    expect(screen.queryByRole("button", { name: "Save angle" })).toBeNull();
  });

  it("saves a pick on the pick's own revision, and clears it with None", async () => {
    const { w, handlers } = world({ revision: 0 });
    const setAngle = vi.fn((req: unknown) => {
      const r = req as SetCampaignDefaultAngleRequest;
      w.pick = { angle: r.angleId ? small : undefined, revision: r.expectedRevision + 1 };
      return { campaignId: "cmp-1", ...w.pick };
    });
    renderGtm(<CampaignAngle campaign={campaign} />, { ...handlers, "GtmService.SetCampaignDefaultAngle": setAngle });
    fireEvent.change(await picker(), { target: { value: "a-1" } });
    fireEvent.click(screen.getByRole("button", { name: "Save angle" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Save angle" })).toBeNull());
    expect(await picker()).toHaveValue("a-1");
    fireEvent.change(await picker(), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Save angle" }));
    await waitFor(() => expect(setAngle).toHaveBeenCalledTimes(2));
    expect(setAngle.mock.calls.map(([r]) => r)).toEqual([
      expect.objectContaining({ campaignId: "cmp-1", angleId: "a-1", expectedRevision: 0 }),
      expect.objectContaining({ campaignId: "cmp-1", angleId: "", expectedRevision: 1 }),
    ]);
  });

  it("keeps the choice when someone else changed it meanwhile, and says what it is now", async () => {
    const { w, handlers } = world({ revision: 1 });
    const setAngle = vi.fn(() => {
      throw new ConnectError("changed", Code.Aborted);
    });
    renderGtm(<CampaignAngle campaign={campaign} />, { ...handlers, "GtmService.SetCampaignDefaultAngle": setAngle });
    fireEvent.change(await picker(), { target: { value: "a-2" } });
    w.pick = { angle: small, revision: 2 };
    fireEvent.click(screen.getByRole("button", { name: "Save angle" }));
    expect(await screen.findByTestId("gtm-campaign-angle-moved")).toHaveTextContent("It is now “Small batch”");
    expect(await picker()).toHaveValue("a-2");
    fireEvent.click(screen.getByRole("button", { name: "Save angle" }));
    await waitFor(() => expect(setAngle).toHaveBeenLastCalledWith(expect.objectContaining({ angleId: "a-2", expectedRevision: 2 })));
  });

  it("keeps showing a pick that is not active, with what it means for the next draft", async () => {
    renderGtm(<CampaignAngle campaign={campaign} />, world({ angle: old, revision: 3 }).handlers);
    expect(await picker()).toHaveValue("a-4");
    expect(within(await picker()).getByRole("option", { name: "Old news (archived)" })).toBeInTheDocument();
    expect(screen.getByTestId("gtm-campaign-angle-note")).toHaveTextContent("drafts are written without an angle");
    expect(anglePickNote(draft, GtmCampaignStatus.DRAFT)).toMatch(/used while this campaign is a draft/);
    expect(anglePickNote(draft, GtmCampaignStatus.ACTIVE)).toMatch(/written without an angle/);
    expect(anglePickNote(small, GtmCampaignStatus.ACTIVE)).toBeNull();
  });
});
