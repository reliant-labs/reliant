// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import { planApprovalBatch, STATUS_NOTICE_REASON } from "../approvalCard";
import { isStatusNoticeTitle, parseStatusNotice } from "../statusNotice";

// The server's five titles (status_notice_publish_test.go).
const titles = [
  "Publish a status notice on prod",
  "Take down a status notice on prod",
  "Cancel a maintenance window on prod",
  "End a maintenance window now on prod",
  "Change a maintenance window on prod",
];

describe("isStatusNoticeTitle", () => {
  it.each(titles)("knows %s", (title) => {
    expect(isStatusNoticeTitle(title)).toBe(true);
  });

  it("claims no other approval", () => {
    expect(isStatusNoticeTitle("Publish the package?")).toBe(false);
  });
});

describe("parseStatusNotice", () => {
  const request = { incidentId: "si_1", updateId: "su_1", expectedRevision: "1", action: "STATUS_NOTICE_ACTION_PUBLISH_UPDATE", shown: {} };

  it("reads a request", () => {
    expect(parseStatusNotice(JSON.stringify(request))?.verb).toBe("publish");
  });

  it.each([
    ["is not JSON", "{"],
    ["has a field this app doesn't know", JSON.stringify({ ...request, later: 1 })],
    ["has nothing to show", JSON.stringify({ ...request, shown: undefined })],
    ["names no action", JSON.stringify({ ...request, action: "STATUS_NOTICE_ACTION_UNSPECIFIED" })],
    [
      "changes a window without showing it after the change",
      JSON.stringify({ maintenanceId: "sm_1", expectedRevision: "1", action: "STATUS_NOTICE_ACTION_UPDATE_MAINTENANCE", change: {}, shown: {} }),
    ],
    ["would also give a standing permission", JSON.stringify({ ...request, allowWithoutAsking: true })],
    ["holds a value this app has no word for", JSON.stringify({ ...request, shown: { impact: 99 } })],
  ])("refuses one that %s", (_, json) => {
    expect(parseStatusNotice(json)).toBeNull();
  });
});

describe("planApprovalBatch", () => {
  it("never puts a status notice in Approve all", () => {
    // A chat's approval carries the card; an Inbox row has only the title.
    const carried = { id: "a", title: "Something else", statusNotice: { grantRequestJson: "{}" } };
    const titled = { id: "b", title: titles[0]! };
    const plan = planApprovalBatch([carried, titled, { id: "c", title: "Deploy to production?" }]);

    expect(plan.together.map((a) => a.id)).toEqual(["c"]);
    expect(plan.apart.map((a) => [a.approval.id, a.reason])).toEqual([
      ["a", STATUS_NOTICE_REASON],
      ["b", STATUS_NOTICE_REASON],
    ]);
  });
});
