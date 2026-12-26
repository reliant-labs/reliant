import { describe, expect, it } from "vitest";

import { AgentMessageKind, DisplayStyle, MessageRole } from "@/gen/reliant/v1/chat_pb";

import { hasSeveralHumanAuthors, messageAuthorLabel } from "../messageAuthors";

type M = Parameters<typeof hasSeveralHumanAuthors>[0][number];
const user = (authorUserId?: string): M => ({ role: MessageRole.USER, authorUserId }) as M;
const assistant = (): M => ({ role: MessageRole.ASSISTANT }) as M;

// Labels appear only once a chat has more than one human author
// (chat-collaboration.md §6.5): a chat its owner alone writes in looks as it did.
describe("hasSeveralHumanAuthors", () => {
  it("is false for a chat only its owner writes in", () => {
    expect(hasSeveralHumanAuthors([user(), assistant(), user(), assistant()])).toBe(false);
  });

  it("is true once a member writes beside the owner", () => {
    expect(hasSeveralHumanAuthors([user(), assistant(), user("u-dana")])).toBe(true);
  });

  it("is true for two members with no message from the owner", () => {
    expect(hasSeveralHumanAuthors([user("u-dana"), user("u-sam")])).toBe(true);
  });

  it("ignores an agent's message and a hidden one", () => {
    const fromAgent = { role: MessageRole.USER, sender: { threadId: "t", kind: AgentMessageKind.MESSAGE } } as M;
    const hidden = { role: MessageRole.USER, displayStyle: DisplayStyle.HIDDEN, authorUserId: "u-dana" } as M;
    expect(hasSeveralHumanAuthors([user(), fromAgent, hidden])).toBe(false);
  });
});

describe("messageAuthorLabel", () => {
  const names = new Map([
    ["u-alex", "Alex"],
    ["u-dana", "Dana"],
  ]);

  it("names the owner from the roster by the chat's owner", () => {
    expect(messageAuthorLabel({ message: {}, ownerUserId: "u-alex", names, me: "u-dana" })).toBe("Alex");
  });

  it("names a member from the roster, before the recorded name", () => {
    expect(messageAuthorLabel({ message: { authorUserId: "u-dana", authorName: "Dana Old" }, ownerUserId: "u-alex", names, me: "u-alex" })).toBe("Dana");
  });

  it("says You for the reader's own message", () => {
    expect(messageAuthorLabel({ message: { authorUserId: "u-dana" }, ownerUserId: "u-alex", names, me: "u-dana" })).toBe("You");
    expect(messageAuthorLabel({ message: {}, ownerUserId: "u-alex", names, me: "u-alex" })).toBe("You");
  });

  it("keeps the name a departed member sent under", () => {
    expect(messageAuthorLabel({ message: { authorUserId: "u-gone", authorName: "Gil" }, ownerUserId: "u-alex", names, me: "u-alex" })).toBe("Gil");
  });

  it("never falls back to an id", () => {
    expect(messageAuthorLabel({ message: { authorUserId: "u-gone" }, ownerUserId: "u-alex", names: new Map(), me: null })).toBe("A member");
    expect(messageAuthorLabel({ message: {}, ownerUserId: "u-alex", names: new Map(), me: null })).toBe("The chat's owner");
  });
});
