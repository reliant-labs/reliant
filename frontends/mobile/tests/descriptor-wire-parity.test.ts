import { expect, it } from "@jest/globals";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  ListChatsRequestSchema as nativeChats,
  ListChatsResponseSchema as nativeChatsResponse,
} from "../src/gen/reliant/v1/chat_pb";
import {
  ListWorktreesRequestSchema as nativeWorktrees,
  ListWorktreesResponseSchema as nativeWorktreesResponse,
} from "../src/gen/reliant/v1/worktree_pb";
import {
  ListChatsRequestSchema as webChats,
  ListChatsResponseSchema as webChatsResponse,
} from "../../web/src/gen/reliant/v1/chat_pb";
import {
  ListWorktreesRequestSchema as webWorktrees,
  ListWorktreesResponseSchema as webWorktreesResponse,
} from "../../web/src/gen/reliant/v1/worktree_pb";

// These are the fields used to scope and page the mobile workspace and new-chat
// screens. This is not a claim about all fields or all RPCs in either schema.
it("exchanges the selected chat and worktree list fields in both directions", () => {
  const chatRequest = { projectId: "project-1", orgId: "org-1", limit: 40 };
  const worktreeRequest = { projectId: "project-1", limit: 20, pageToken: "page-2" };
  const chatResponse = {
    chats: [{ id: "chat-1", projectId: "project-1" }],
    total: 1,
    lastUserUpdateSequence: 9007199254740993n,
    nextPageToken: "next-chat",
  };
  const worktreeResponse = {
    worktrees: [{ id: "worktree-1", projectId: "project-1", name: "Workspace", branch: "feature" }],
    total: 1,
    nextPageToken: "next-worktree",
  };

  expect(
    fromBinary(webChats, toBinary(nativeChats, create(nativeChats, chatRequest))),
  ).toMatchObject(chatRequest);
  expect(fromBinary(nativeChats, toBinary(webChats, create(webChats, chatRequest)))).toMatchObject(
    chatRequest,
  );
  expect(
    fromBinary(webWorktrees, toBinary(nativeWorktrees, create(nativeWorktrees, worktreeRequest))),
  ).toMatchObject(worktreeRequest);
  expect(
    fromBinary(nativeWorktrees, toBinary(webWorktrees, create(webWorktrees, worktreeRequest))),
  ).toMatchObject(worktreeRequest);
  expect(
    fromBinary(
      webChatsResponse,
      toBinary(nativeChatsResponse, create(nativeChatsResponse, chatResponse)),
    ),
  ).toMatchObject(chatResponse);
  expect(
    fromBinary(
      nativeChatsResponse,
      toBinary(webChatsResponse, create(webChatsResponse, chatResponse)),
    ),
  ).toMatchObject(chatResponse);
  expect(
    fromBinary(
      webWorktreesResponse,
      toBinary(nativeWorktreesResponse, create(nativeWorktreesResponse, worktreeResponse)),
    ),
  ).toMatchObject(worktreeResponse);
  expect(
    fromBinary(
      nativeWorktreesResponse,
      toBinary(webWorktreesResponse, create(webWorktreesResponse, worktreeResponse)),
    ),
  ).toMatchObject(worktreeResponse);
});
