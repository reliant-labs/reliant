/**
 * Sharing a chat with its organization, for web and native alike: who may be
 * offered it, and what it discloses. The server is the authority
 * (SharingService refuses anyone else).
 */

/** What a member of the org can see of a shared chat, and what they cannot. */
export const SHARED_CHAT_SEES = [
  "The conversation, as it happens",
  "Each tool call and its input: commands, file paths and edits",
  "Plans, tasks and questions",
  "What was said in voice calls",
] as const;

export const SHARED_CHAT_DOES_NOT_SEE = [
  "Tool results: file contents and command output",
  "Your machine, workspace or local path",
  "Anything they could act with: they cannot send, approve or answer",
] as const;

/** Only a chat's owner shares it (a viewer reads someone else's), and only a chat of an org. */
export function canShareChat(chat: { orgId?: string; viewerAccess?: boolean } | null | undefined): boolean {
  return !!chat && !chat.viewerAccess && !!chat.orgId;
}

/** What the share dialog says, for a chat that is `shared` now or is not. */
export function shareChatWords(
  orgName: string,
  shared: boolean,
): { title: string; description: string; note?: string; confirm: string; done: string } {
  if (shared) {
    return {
      title: `Stop sharing with ${orgName}?`,
      description: `Members of ${orgName} will no longer see this chat. You can share it again at any time.`,
      confirm: "Stop sharing",
      done: "Stopped sharing",
    };
  }
  return {
    title: `Share with ${orgName}`,
    description: `Every member of ${orgName} will be able to open this chat and follow it live, read-only. Anyone who leaves ${orgName} loses access.`,
    note: `Tool inputs are shared as written, so a secret typed into a command is visible. An admin of ${orgName} can make the chat private again.`,
    confirm: `Share with ${orgName}`,
    done: `Shared with ${orgName}`,
  };
}
