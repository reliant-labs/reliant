import { expect, it } from "vitest";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { ListChatsRequestSchema, ListChatsResponseSchema } from "../../gen/reliant/v1/chat_pb";
import { ListWorktreesRequestSchema, ListWorktreesResponseSchema } from "../../gen/reliant/v1/worktree_pb";
import fixtures from "./fixtures.json";

// The mobile test independently encodes and decodes the same bytes using its
// own generated descriptors and protobuf runtime; only selected fields are covered.
it("reads and writes the shared chat and worktree list wire fixtures", () => {
  const chatRequest = { projectId: "project-1", orgId: "org-1", limit: 40 };
  const worktreeRequest = { projectId: "project-1", limit: 20, pageToken: "page-2" };
  const chatResponse = {
    chats: [{ id: "chat-1", projectId: "project-1" }], total: 1,
    lastUserUpdateSequence: 9007199254740993n, nextPageToken: "next-chat",
  };
  const worktreeResponse = {
    worktrees: [{ id: "worktree-1", projectId: "project-1", name: "Workspace", branch: "feature" }],
    total: 1, nextPageToken: "next-worktree",
  };
  const bytes = (hex: string) => Uint8Array.from(Buffer.from(hex, "hex"));
  const hex = (value: Uint8Array) => Buffer.from(value).toString("hex");

  expect(fromBinary(ListChatsRequestSchema, bytes(fixtures.chatRequest))).toMatchObject(chatRequest);
  expect(hex(toBinary(ListChatsRequestSchema, create(ListChatsRequestSchema, chatRequest)))).toBe(fixtures.chatRequest);
  expect(fromBinary(ListWorktreesRequestSchema, bytes(fixtures.worktreeRequest))).toMatchObject(worktreeRequest);
  expect(hex(toBinary(ListWorktreesRequestSchema, create(ListWorktreesRequestSchema, worktreeRequest)))).toBe(fixtures.worktreeRequest);
  expect(fromBinary(ListChatsResponseSchema, bytes(fixtures.chatResponse))).toMatchObject(chatResponse);
  expect(hex(toBinary(ListChatsResponseSchema, create(ListChatsResponseSchema, chatResponse)))).toBe(fixtures.chatResponse);
  expect(fromBinary(ListWorktreesResponseSchema, bytes(fixtures.worktreeResponse))).toMatchObject(worktreeResponse);
  expect(hex(toBinary(ListWorktreesResponseSchema, create(ListWorktreesResponseSchema, worktreeResponse)))).toBe(fixtures.worktreeResponse);
});
