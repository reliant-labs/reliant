// Copyright (c) 2026 Reliant Labs

/**
 * A connection's access request in the Inbox (INBOX_ITEM_KIND_CONNECTION_GRANT_REQUEST):
 * its own section, a row naming the connection and the workflow, and the
 * request's card opened under it. The server lists it to the connection's
 * admins only; the card offers Approve (through the review, with the
 * request's id) and Deny to an admin, and nothing to anyone else.
 */
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { InboxCategory, InboxItemKind, InboxItemSchema, type InboxItem as InboxItemData } from "@/gen/reliant/v1/inbox_pb";
import type { MyOrg } from "@/services/controlPlane/orgs";

const mocks = vi.hoisted(() => ({ role: "admin" as string, decide: vi.fn(), preview: vi.fn() }));

vi.mock("@/hooks/useOrgs", async (importOriginal) => {
  const org = (): MyOrg => ({ id: "org-acme", name: "Acme", slug: "acme", role: mocks.role, isOwner: false, isDefault: true });
  return { ...(await importOriginal<typeof import("@/hooks/useOrgs")>()), useActiveOrg: () => ({ active: org(), orgs: [org()], activeOrgId: "org-acme" }) };
});
vi.mock("@/hooks/sharing-queries", () => ({ useOrgMemberNames: () => new Map([["u-maya", "Maya"]]) }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => ({ id: "u-alex", isApiKey: false }) }));
vi.mock("@/components/runs/useOpenRun", () => ({ useOpenRun: () => vi.fn() }));

import { InboxItem } from "../InboxItem";
import { sectionInboxItems } from "../InboxPage";
import { renderInboxAt } from "./inboxTestUtils";

const DIGEST = "wfc1:9c4e2b6a17f0";
const YAML = "nodes:\n  - id: find_company\n    uses: http/request@1\n    with:\n      connection: attio\n      url: https://api.attio.com/v2/x\n";

function grantItem(): InboxItemData {
  return create(InboxItemSchema, {
    kind: InboxItemKind.CONNECTION_GRANT_REQUEST,
    category: InboxCategory.NEEDS_YOU,
    itemId: "connection_grant_request:req-1",
    waitingSince: new Date(Date.now() - 25 * 60_000).toISOString(),
    payload: {
      case: "connectionGrantRequest",
      value: {
        requestId: "req-1",
        connectionId: "conn-attio",
        connectionName: "Attio",
        orgId: "org-acme",
        requestedBy: "u-maya",
        workflow: { source: "account", workflowId: "wfd-1", definitionDigest: DIGEST, displayName: "Enrich new leads" },
      },
    },
  });
}

beforeEach(() => {
  mocks.role = "admin";
  mocks.decide.mockReset().mockResolvedValue({});
  mocks.preview.mockReset().mockResolvedValue({
    definitionDigest: DIGEST,
    yaml: YAML,
    displayName: "Enrich new leads",
    references: [{ workflowRef: "", nodeId: "find_company", nodeKind: "http/request@1", urlHosts: ["api.attio.com"], line: 2 }],
  });
  setTransport(
    mockTransport({
      "ConnectionService.DecideConnectionGrantRequest": (req) => mocks.decide(req),
      "ConnectionService.PreviewWorkflowDigest": (req) => mocks.preview(req),
      "ConnectionService.GetConnection": () => ({ connection: { id: "conn-attio", accessMode: 2, allowedHosts: ["api.attio.com"] } }),
    }),
  );
});

describe("the Inbox's connection access request", () => {
  it("has its own section", () => {
    expect(sectionInboxItems([grantItem()]).map((s) => s.title)).toEqual(["Connection access requests"]);
  });

  it("gives an admin the request's card: Approve through the review, by the request's id, with the reviewed digest", async () => {
    renderInboxAt(<ul><InboxItem item={grantItem()} showProject={false} onDismiss={vi.fn()} /></ul>);
    const row = await screen.findByTestId("inbox-item-connection_grant_request:req-1");
    expect(row).toHaveTextContent("Attio");
    expect(row).toHaveTextContent("Enrich new leads was refused Attio and asks to use it.");
    expect(row).toHaveTextContent("asked by Maya");
    expect(within(row).getByRole("group", { name: "Enrich new leads asks to use Attio" })).toBeInTheDocument();
    await userEvent.click(within(row).getByRole("button", { name: "Review and approve" }));
    const dialog = await screen.findByRole("dialog", { name: "Approve Enrich new leads?" });
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Approve" })).toBeEnabled());
    expect(mocks.preview).toHaveBeenCalledWith(expect.objectContaining({ requestId: "req-1" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(mocks.decide).toHaveBeenCalledWith(expect.objectContaining({ id: "req-1", approve: true, reviewedDigest: DIGEST, ownerOrgId: "org-acme" })));
  });

  it("offers a member no decision", async () => {
    mocks.role = "member";
    renderInboxAt(<ul><InboxItem item={grantItem()} showProject={false} onDismiss={vi.fn()} /></ul>);
    const row = await screen.findByTestId("inbox-item-connection_grant_request:req-1");
    const card = within(row).getByTestId("connection-grant-card-req-1");
    expect(card).toHaveTextContent("An owner or admin of Acme decides it");
    expect(within(card).queryByRole("button")).toBeNull();
  });
});
