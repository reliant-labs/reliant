import { describe, expect, it } from "vitest";

import { ChatAccessLevel } from "@/gen/reliant/v1/chat_pb";

import { canReplyIn, chatAccessChipLabel, chatAccessOf, isReplyingMember } from "../chatAccess";

// Who may send in a chat (chat-collaboration.md §2): the owner, and a member
// the owner granted reply or manage. viewer_access is true for every
// non-owner, so the level alone opens the composer, and anything but a known
// reply or manage level reads as view.
describe("chatAccessOf", () => {
  const cases: [string, { viewerAccess: boolean; accessLevel?: ChatAccessLevel }, string, boolean][] = [
    ["the owner (no level is sent)", { viewerAccess: false }, "owner", true],
    ["a manage member", { viewerAccess: true, accessLevel: ChatAccessLevel.MANAGE }, "manage", true],
    ["a reply member", { viewerAccess: true, accessLevel: ChatAccessLevel.REPLY }, "reply", true],
    ["a view member", { viewerAccess: true, accessLevel: ChatAccessLevel.VIEW }, "view", false],
    ["an org-wide viewer of an older server (no level)", { viewerAccess: true }, "view", false],
    ["an unspecified level", { viewerAccess: true, accessLevel: ChatAccessLevel.UNSPECIFIED }, "view", false],
    ["a level this app does not know", { viewerAccess: true, accessLevel: 99 as ChatAccessLevel }, "view", false],
  ];
  for (const [name, chat, access, replies] of cases) {
    it(name, () => {
      expect(chatAccessOf(chat)).toBe(access);
      expect(canReplyIn(chat)).toBe(replies);
      expect(isReplyingMember(chat)).toBe(access === "reply" || access === "manage");
    });
  }

  it("reads a chat that has not loaded as view", () => {
    expect(chatAccessOf(undefined)).toBe("view");
    expect(canReplyIn(null)).toBe(false);
  });
});

describe("chatAccessChipLabel", () => {
  it("names the owner's share and each member level; anything else reads as read only", () => {
    expect(chatAccessChipLabel({ viewerAccess: false })).toBe("Shared");
    expect(chatAccessChipLabel({ viewerAccess: true, accessLevel: ChatAccessLevel.MANAGE })).toBe("Can manage");
    expect(chatAccessChipLabel({ viewerAccess: true, accessLevel: ChatAccessLevel.REPLY })).toBe("Can reply");
    expect(chatAccessChipLabel({ viewerAccess: true, accessLevel: ChatAccessLevel.VIEW })).toBe("Read only");
    expect(chatAccessChipLabel({ viewerAccess: true })).toBe("Read only");
  });
});
