// Copyright (c) 2026 Reliant Labs

/**
 * "Share by link" in the item drawer: Create link makes and activates a link
 * and shows its URL once; an agent's DRAFT waits for a person's Activate;
 * Revoke asks first; a server without share links says so.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmShareLinkSchema, GtmShareLinkStatus } from "@/gen/reliant/v1/gtm_share_pb";

import { linkState, opensLabel, SHARE_LINKS_OFF, SharePanel } from "../SharePanel";
import { renderGtm, TEST_ORG } from "./gtmHarness";

const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const draft = create(GtmShareLinkSchema, {
  id: "l-1",
  itemId: "item-1",
  status: GtmShareLinkStatus.DRAFT,
  recipientLabel: "Jane Doe (Acme Ventures)",
  createdByKind: GtmActorKind.AGENT,
  revision: 1,
});
const active = create(GtmShareLinkSchema, {
  id: "l-2",
  itemId: "item-1",
  status: GtmShareLinkStatus.ACTIVE,
  label: "Partners",
  viewCount: 2,
  firstViewedAt: timestampFromDate(new Date("2026-12-02T10:00:00Z")),
  revision: 2,
});

describe("SharePanel", () => {
  it("makes and activates a link in one press, and shows its URL once", async () => {
    const createLink = vi.fn(() => ({ link: { ...active, id: "l-3", url: "https://share.example.com/s/tok" } }));
    renderGtm(<SharePanel itemId="item-1" itemTitle="November update" />, {
      "GtmService.ListShareLinks": { response: { links: [] } },
      "GtmService.CreateShareLink": createLink,
    });
    fireEvent.click(await screen.findByRole("button", { name: "Create a share link to November update" }));
    const fresh = await screen.findByTestId("gtm-share-link-fresh");
    expect(within(fresh).getByText("https://share.example.com/s/tok")).toBeInTheDocument();
    expect(within(fresh).getByText(/shown only once/)).toBeInTheDocument();
    expect(createLink).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, activate: true, target: { case: "itemId", value: "item-1" } }));
    fireEvent.click(within(fresh).getByRole("button", { name: "Done" }));
    expect(screen.queryByTestId("gtm-share-link-fresh")).not.toBeInTheDocument();
  });

  it("lists links with their state and opens; a person activates an agent's draft on its revision", async () => {
    const activate = vi.fn(() => ({ link: { ...draft, status: GtmShareLinkStatus.ACTIVE, revision: 2 } }));
    renderGtm(<SharePanel itemId="item-1" itemTitle="November update" />, {
      "GtmService.ListShareLinks": { response: { links: [draft, active] } },
      "GtmService.ActivateShareLink": activate,
    });
    const row = await screen.findByTestId("gtm-share-link-l-1");
    expect(within(row).getByText("Jane Doe (Acme Ventures)")).toBeInTheDocument();
    expect(within(row).getByText("Draft")).toBeInTheDocument();
    expect(within(screen.getByTestId("gtm-share-link-l-2")).getByText(/Opened 2 times/)).toBeInTheDocument();
    fireEvent.click(within(row).getByRole("button", { name: "Activate the link for Jane Doe (Acme Ventures)" }));
    await waitFor(() => expect(activate).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "l-1", expectedRevision: 1 })));
  });

  it("asks before revoking", async () => {
    const revoke = vi.fn(() => ({ link: { ...active, status: GtmShareLinkStatus.REVOKED } }));
    renderGtm(<SharePanel itemId="item-1" itemTitle="November update" />, {
      "GtmService.ListShareLinks": { response: { links: [active] } },
      "GtmService.RevokeShareLink": revoke,
    });
    fireEvent.click(await screen.findByRole("button", { name: "Revoke the link for Partners" }));
    expect(revoke).not.toHaveBeenCalled();
    fireEvent.click(await screen.findByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(revoke).toHaveBeenCalledWith(expect.objectContaining({ id: "l-2", expectedRevision: 2 })));
  });

  it("says share links are off rather than failing on every press", async () => {
    renderGtm(<SharePanel itemId="item-1" itemTitle="November update" />, {
      "GtmService.ListShareLinks": { response: { links: [] } },
      "GtmService.CreateShareLink": { error: new ConnectError("share links are not turned on for this server", Code.Unavailable) },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Create a share link to November update" }));
    expect(await screen.findByText(SHARE_LINKS_OFF)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create a share link to November update" })).toBeDisabled();
    expect(toasts.error).not.toHaveBeenCalled();
  });

  it("words a link's state", () => {
    expect(linkState(draft)).toBe("Draft");
    expect(linkState(active)).toBe("Active");
    expect(linkState(create(GtmShareLinkSchema, { ...active, expiresAt: timestampFromDate(new Date("2026-01-01T00:00:00Z")) }), Date.parse("2026-06-01"))).toBe("Expired");
    expect(opensLabel(create(GtmShareLinkSchema, { ...active, viewCount: 0 }))).toBe("Not opened yet");
    expect(opensLabel(create(GtmShareLinkSchema, { ...active, viewCount: 1, firstViewedAt: undefined }))).toBe("Opened once");
  });
});
