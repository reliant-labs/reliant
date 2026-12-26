// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { InboxCategory, InboxItemKind, InboxItemSchema } from "@/gen/reliant/v1/inbox_pb";
import { gtmPath } from "@/lib/paths";

import { InboxItem } from "../InboxItem";
import { renderInboxAt } from "./inboxTestUtils";

const item = (count: number) =>
  create(InboxItemSchema, {
    itemId: "gtm_review:org-acme@20261225T080000.000000", kind: InboxItemKind.GTM_REVIEW, category: InboxCategory.NEEDS_YOU,
    waitingSince: new Date(Date.now() - 60_000).toISOString(), payload: { case: "gtmReview", value: { orgId: "org-acme", count } },
  });

describe("an org's GTM work in the Inbox", () => {
  it.each([
    [43, "43 GTM items waiting for you"],
    [1, "1 GTM item waiting for you"],
  ])("%i: says how many wait and opens the review page", async (count, title) => {
    const { router } = renderInboxAt(<ul><InboxItem item={item(count)} showProject={false} onDismiss={vi.fn()} /></ul>);
    expect(await screen.findByText(title)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Review" })).toHaveAttribute("href", gtmPath("review", { org: "org-acme" }));
    expect(screen.getByRole("button", { name: `Dismiss ${title}` })).toBeInTheDocument();
    // In the app, without loading the page again.
    fireEvent.click(screen.getByRole("link", { name: "Review" }));
    await waitFor(() => expect(router.state.location.pathname).toBe(gtmPath("review", { org: "org-acme" })));
  });
});
