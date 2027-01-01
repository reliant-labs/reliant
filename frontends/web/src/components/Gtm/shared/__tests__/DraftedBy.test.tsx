// Copyright (c) 2026 Reliant Labs

/**
 * An item says which agent drafted it: the owner can adjust the workflow and
 * open the run, a teammate sees whose it is, a plain chat links to the chat,
 * and a person's item says nothing.
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import { GtmItemFormat, GtmItemSchema, GtmItemStatus, type GtmItemDraftedBySchema } from "@/gen/reliant/v1/gtm_pb";

import { ItemDialog } from "../ItemDialog";
import { renderGtm, TEST_ORG } from "./gtmHarness";

const ME = "u-me";
vi.mock("@/lib/auth/use-auth", async (original) => ({ ...(await original<object>()), useAuthUserId: () => ME }));

afterEach(cleanup);

const item = create(GtmItemSchema, { id: "item-1", orgId: TEST_ORG, format: GtmItemFormat.LONG_POST, title: "Launch post", bodyMd: "Text.", status: GtmItemStatus.REVIEW, revision: 3 });

async function open(draftedBy?: MessageInitShape<typeof GtmItemDraftedBySchema>) {
  renderGtm(<ItemDialog itemId="item-1" onClose={() => {}} />, {
    "GtmService.GetItem": { response: { item, draftedBy } },
    "GtmService.ListCampaigns": { response: { campaigns: [] } },
    "GtmService.ListChannels": { response: { channels: [] } },
    "GtmService.ListAssets": { response: { assets: [] } },
    "GtmService.ListShareLinks": { response: { links: [] } },
    "GtmService.CheckClaims": { response: { findings: [] } },
  });
  await screen.findByText("Text.");
}

const workflow = { workflowId: "wf-1", workflowName: "Weekly posts", workflowSlug: "weekly-posts" };

it("lets the owner adjust the workflow and open its run", async () => {
  await open({ ...workflow, workflowOwnerId: ME, chatId: "chat-1" });
  const by = within(screen.getByTestId("gtm-item-drafted-by"));
  expect(by.getByText("Weekly posts")).toBeInTheDocument();
  expect(by.getByRole("link", { name: "Adjust Weekly posts" })).toHaveAttribute("href", expect.stringMatching(/\/workflow\/weekly-posts$/));
  expect(by.getByRole("link", { name: "Open run" })).toHaveAttribute("href", expect.stringMatching(/\/workflows\/runs\/chat-1$/));
  expect(by.queryByText(/Owner/)).toBeNull();
});

it("tells a teammate whose workflow it is, with nothing to open", async () => {
  await open({ ...workflow, workflowOwnerId: "u-mate" });
  const by = within(screen.getByTestId("gtm-item-drafted-by"));
  expect(by.getByText(/^Owner:/)).toBeInTheDocument();
  expect(by.queryAllByRole("link")).toHaveLength(0);
});

it("links a draft from a plain chat to that chat", async () => {
  await open({ chatId: "chat-1" });
  const by = within(screen.getByTestId("gtm-item-drafted-by"));
  expect(by.getByText("An agent in a chat")).toBeInTheDocument();
  expect(by.getByRole("link", { name: "Open chat" })).toHaveAttribute("href", expect.stringMatching(/\/c\/chat-1$/));
});

it("says nothing of an item no agent drafted, or that the person may not be told of", async () => {
  await open();
  expect(screen.queryByText("Drafted by")).toBeNull();
});
