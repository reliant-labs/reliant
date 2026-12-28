import { create } from "@bufbuild/protobuf";
import { expect, it } from "@jest/globals";
import { InboxItemSchema } from "../src/gen/reliant/v1/inbox_pb";
import { describeInboxItem } from "../src/lib/inbox-item";

it("uses the approval prompt and links to the exact pending approval", () => {
  const item = create(InboxItemSchema, {
    chatTitle: "Release plan",
    payload: { case: "approval", value: { approvalId: "a1", title: "Review the release plan?" } },
  });
  expect(describeInboxItem(item)).toMatchObject({
    title: "Review the release plan?",
    detail: "Release plan",
    action: "Approval",
    focus: { kind: "approval", id: "a1" },
  });
});

it("distinguishes a nonblocking question from a machine wait", () => {
  const question = create(InboxItemSchema, {
    projectName: "Mobile",
    payload: { case: "question", value: { questionId: "q1", async: true } },
  });
  expect(describeInboxItem(question)).toMatchObject({
    title: "Answer a question",
    detail: "Mobile",
    action: "Follow-up question",
    focus: { kind: "question", id: "q1" },
  });
  const waiting = create(InboxItemSchema, {
    chatTitle: "Release plan",
    payload: { case: "waitingForMachine", value: { daemonName: "Build Mac" } },
  });
  expect(describeInboxItem(waiting)).toMatchObject({
    action: "Waiting",
    detail: "Release plan · Build Mac",
    focus: undefined,
  });
});
