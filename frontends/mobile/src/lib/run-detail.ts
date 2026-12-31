import type { Chat } from "../gen/reliant/v1/chat_pb";
import { getIdentityEpoch } from "./auth/session-token";
import { chats } from "./chats";

/** The server-shaped, read-only information needed to display a run's status. */
export type RunDetail = Pick<
  Chat,
  | "id"
  | "orgId"
  | "title"
  | "userId"
  | "workflowName"
  | "workflowState"
  | "workflowStopReason"
  | "activity"
  | "workingThreads"
  | "visibility"
  | "viewerAccess"
  | "accessLevel"
  | "sharedAt"
>;

/**
 * Read a run by its canonical chat ID. The caller must cancel the signal when
 * its identity, verified active organization, or route changes, and discard
 * any earlier result. No cache or additional reads are performed here.
 *
 * Legacy chats without orgId belong to their creator's default org, which this
 * ID-only response cannot establish. Do not guess that it is the active org.
 */
export async function readRunDetail(
  chatId: string,
  activeOrgId: string | undefined,
  signal: AbortSignal,
): Promise<RunDetail | undefined> {
  if (!chatId || !activeOrgId || signal.aborted) return undefined;
  const epoch = getIdentityEpoch();
  let chat: Chat | undefined;
  try {
    ({ chat } = await chats.getChat({ chatId }, { signal }));
  } catch (error) {
    if (signal.aborted || getIdentityEpoch() !== epoch) return undefined;
    throw error;
  }
  if (
    signal.aborted ||
    getIdentityEpoch() !== epoch ||
    !chat ||
    chat.id !== chatId ||
    chat.orgId !== activeOrgId
  )
    return undefined;
  return {
    id: chat.id,
    orgId: chat.orgId,
    title: chat.title,
    userId: chat.userId,
    workflowName: chat.workflowName,
    workflowState: chat.workflowState,
    workflowStopReason: chat.workflowStopReason,
    activity: chat.activity,
    workingThreads: chat.workingThreads,
    visibility: chat.visibility,
    viewerAccess: chat.viewerAccess,
    accessLevel: chat.accessLevel,
    sharedAt: chat.sharedAt,
  };
}
