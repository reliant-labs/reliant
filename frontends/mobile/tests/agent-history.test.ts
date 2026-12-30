import { expect, it } from "@jest/globals";
import { ChatActivity } from "../src/gen/reliant/v1/chat_pb";
import { groupHistory } from "../src/lib/agent-history";

const chats = [
  { id: "finished", title: "Release notes", activity: ChatActivity.IDLE },
  { id: "running", title: "Release candidate", activity: ChatActivity.RUNNING },
  { id: "waiting", title: "Review approval", activity: ChatActivity.AWAITING_INPUT },
  { id: "failed", title: "Build mobile", activity: ChatActivity.ERROR },
];

it("surfaces attention before live work without reordering chats inside each section", () => {
  expect(groupHistory(chats, "").map(({ key, data }) => [key, data.map(({ id }) => id)])).toEqual([
    ["attention", ["waiting", "failed"]],
    ["live", ["running"]],
    ["recent", ["finished"]],
  ]);
});

it("searches the loaded titles and omits empty sections", () => {
  expect(groupHistory(chats, " RELEASE  ").map(({ key }) => key)).toEqual(["live", "recent"]);
  expect(groupHistory(chats, "no such chat")).toEqual([]);
});
