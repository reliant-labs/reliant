import type { WorktreeSummary } from "../gen/reliant/v1/worktree_pb";

/**
 * The workspace a chat runs in, as the chat list carries it. The sidebar groups
 * chats by this, so it never needs the project's full worktree list: what it
 * costs to show chats scales with the chats, not with every workspace an agent
 * ever created.
 */
export type ChatWorkspace = WorktreeSummary;

// Which workspace is a chat's, and when one is closed, are shared with native.
export { isWorkspaceClosed, mainWorkspaceOf, workspaceOfChat } from "@reliantlabs/app-core/chat-visibility";
