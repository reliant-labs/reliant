// Copyright (c) 2026 Reliant Labs

/**
 * The connection-access overlays as the server's contract has them: the Inbox
 * lists access requests to an admin and never to a member, the refused run's
 * chat carries the request's card, and approving and granting each name the
 * digest that was reviewed.
 */
import { createClient } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { ApprovalService } from "@/gen/reliant/v1/approval_pb";
import { ConnectionService, WorkflowSource } from "@/gen/reliant/v1/connection_pb";
import { InboxItemKind, InboxService } from "@/gen/reliant/v1/inbox_pb";

import { createFixtureTransport, defineFixturePack } from "../../transport";
import { shopAppPack } from "../app";
import { SHOP_READ_ONLY_MESSAGE } from "../index";
import { SHOP_OVERLAYS } from "../overlays";
import { ATTIO_CONNECTION_ID, GRANT_CARD_CHAT } from "../overlays/connectionAccess";
import { demoNow, resetDemoNowForTests } from "../shopStory";

const FIXED_NOW = Date.UTC(2026, 11, 9, 22, 0);

function served(overlay: string) {
  const pack = defineFixturePack({ name: "test", extends: [shopAppPack({ now: FIXED_NOW }), SHOP_OVERLAYS[overlay]()] });
  return createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
}

beforeEach(() => resetDemoNowForTests(FIXED_NOW));
afterEach(() => resetDemoNowForTests());

describe("connection-access overlays", () => {
  it("list the pending requests in an admin's Inbox, and none in a member's", async () => {
    const kinds = async (overlay: string) =>
      (await createClient(InboxService, served(overlay)).listInbox({})).items.filter((i) => i.kind === InboxItemKind.CONNECTION_GRANT_REQUEST).map((i) => i.itemId);
    expect(await kinds("connection-access")).toEqual(["connection_grant_request:shop-req-enrich", "connection_grant_request:shop-req-crmp"]);
    expect(await kinds("connection-access-member")).toEqual([]);
  });

  it("put the request's card in the refused run's chat", async () => {
    const { approvals } = await createClient(ApprovalService, served("connection-access")).listApprovalsByChat({ chatId: GRANT_CARD_CHAT });
    const card = approvals.find((a) => a.connectionGrant)?.connectionGrant;
    expect(card).toMatchObject({ requestId: "shop-req-enrich", connectionName: "Attio", orgId: "org-acme" });
  });

  it("refuse an approval or a grant that names no reviewed digest", async () => {
    const client = createClient(ConnectionService, served("connection-access"));
    await expect(client.decideConnectionGrantRequest({ id: "shop-req-enrich", approve: true, ownerOrgId: "org-acme" })).rejects.toThrow(/review the workflow/);
    await expect(
      client.grantConnection({ connectionId: ATTIO_CONNECTION_ID, ownerOrgId: "org-acme", workflow: { source: WorkflowSource.ACCOUNT, workflowId: "shop-wfd-crm-sync" } }),
    ).rejects.toThrow(/names the digest/);
    const preview = await client.previewWorkflowDigest({ connectionId: ATTIO_CONNECTION_ID, ownerOrgId: "org-acme", requestId: "shop-req-enrich", workflow: { source: WorkflowSource.ACCOUNT, workflowId: "shop-wfd-lead-enrich" } });
    expect(preview.definitions.map((d) => d.workflowRef)).toEqual(["enrich-new-leads", "project://attio-upsert"]);
    expect(preview.references.find((r) => r.nodeId === "upsert_company")).toMatchObject({ workflowRef: "project://attio-upsert", mayName: true });
    const decided = await client.decideConnectionGrantRequest({ id: "shop-req-enrich", approve: true, ownerOrgId: "org-acme", reviewedDigest: preview.definitionDigest });
    expect(decided.grant?.requestId).toBe("shop-req-enrich");
  });
});
