// Copyright (c) 2025 Reliant Labs

import { CHAT_ACTIVITY, WORKSPACE_STATUS } from "@reliantlabs/app-core/chat-visibility";
import { describe, expect, it } from "vitest";

import { ChatActivity } from "../../gen/reliant/v1/chat_pb";
import { WorktreeStatus } from "../../gen/reliant/v1/worktree_pb";

// The rules themselves run in sidebarGroups.test.ts and the sidebar's tests.
describe("the chat list rules shared with native", () => {
  it("name their values as the protos do", () => {
    expect(WORKSPACE_STATUS).toEqual({
      COMPLETED: WorktreeStatus.COMPLETED,
      ABANDONED: WorktreeStatus.ABANDONED,
    });
    expect(CHAT_ACTIVITY).toEqual({
      IDLE: ChatActivity.IDLE,
      AWAITING_INPUT: ChatActivity.AWAITING_INPUT,
      ERROR: ChatActivity.ERROR,
      PAUSED: ChatActivity.PAUSED,
    });
  });
});
