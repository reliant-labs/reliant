/**
 * What a transcript shows of a message, for web and native alike.
 *
 * Messages are read structurally, so each client passes its own generated
 * protobuf (or SDK) objects. The enum values below are chat.proto's wire
 * values; the shared transcript corpus holds them equal to both clients'
 * generated enums.
 */
import { isLegacySpawnCompletion } from "./legacy-activity";
import { isFoldableAgentMail } from "./turn-work";

export const MESSAGE_ROLE = { USER: 1, ASSISTANT: 2, SYSTEM: 3, TOOL: 4 } as const;
export const DISPLAY_STYLE = { INFO: 1, WARNING: 2, SUCCESS: 3, HIDDEN: 4, TRANSCRIPT: 5 } as const;
export const CONTENT_BLOCK = { TEXT: 1, TOOL_CALL: 2, TOOL_RESULT: 3, THINKING: 5 } as const;

export interface TranscriptBlock {
  type: number;
  id?: string;
  index?: number;
  content?: string;
  input?: string;
  toolCallId?: string;
  toolName?: string;
}

export interface TranscriptSource {
  id: string;
  role: number;
  displayStyle?: number;
  thread?: string;
  attachments?: readonly unknown[];
  sender?: { threadId: string; kind: number };
  contentBlocks?: readonly TranscriptBlock[];
}

/** Text an LLM compaction leaves in place of the history it summarized. */
export const COMPACTION_PREFIX = "This session is being continued from a previous conversation";

function firstText(message: Pick<TranscriptSource, "contentBlocks">): string {
  return message.contentBlocks?.find((block) => block.type === CONTENT_BLOCK.TEXT)?.content ?? "";
}

export function isCompactionMessage(message: Pick<TranscriptSource, "role" | "contentBlocks">): boolean {
  return message.role === MESSAGE_ROLE.SYSTEM && firstText(message).startsWith(COMPACTION_PREFIX);
}

/**
 * How a saved message is presented. `hidden` is context for the model, and a
 * tool message is folded into the call it answers. Everything else is shown:
 * a system row with no display style is how the server says a run was stopped
 * and what to do next, so it is a notice, never hidden.
 */
export function messageKind(
  message: Pick<TranscriptSource, "role" | "displayStyle" | "contentBlocks">,
): "message" | "notice" | "compaction" | "hidden" {
  if (message.displayStyle === DISPLAY_STYLE.HIDDEN || message.role === MESSAGE_ROLE.TOOL) return "hidden";
  if (message.role === MESSAGE_ROLE.USER) return "message";
  if (isCompactionMessage(message)) return "compaction";
  if (message.displayStyle && message.displayStyle !== DISPLAY_STYLE.TRANSCRIPT) return "notice";
  return message.role === MESSAGE_ROLE.ASSISTANT ? "message" : "notice";
}

/**
 * An assistant message with nothing to draw: an LLM call that has not said
 * anything yet. Its row would have no height, and it must not split the work
 * around it.
 */
export function isBlankAssistantMessage(message: TranscriptSource): boolean {
  if (message.role !== MESSAGE_ROLE.ASSISTANT || message.displayStyle || message.attachments?.length) return false;
  return !message.contentBlocks?.some((b) => Boolean(b.content || b.toolName || b.toolCallId || b.input));
}

/** Another agent's or run's mail keeps role USER but is not the person's. */
export function isFromAgent(message: Pick<TranscriptSource, "sender">): boolean {
  return Boolean(message.sender?.threadId);
}

/** The person's own message: what opens a turn and what "my last message" means. */
export function isPersonMessage(message: Pick<TranscriptSource, "role" | "sender">): boolean {
  return message.role === MESSAGE_ROLE.USER && !isFromAgent(message);
}

type ActivityMessage = Pick<TranscriptSource, "role" | "displayStyle" | "attachments" | "sender"> & {
  contentBlocks?: ReadonlyArray<{ type: number; content?: string }>;
};

/** Only successful machine-classified outcomes are routine. */
export function isRoutineActivityMessage(message: ActivityMessage): boolean {
  if (message.displayStyle === DISPLAY_STYLE.WARNING || (message.attachments?.length ?? 0) > 0) return false;
  if (message.sender) {
    // COMPLETION = 2 (chat.proto).
    return Boolean(message.sender.threadId) && message.sender.kind === 2;
  }
  // Older drain_agent_messages writes SYSTEM+INFO without sender metadata.
  // Match its entire Go %q notification grammar, never arbitrary completion prose.
  if (message.role !== MESSAGE_ROLE.SYSTEM || message.displayStyle !== DISPLAY_STYLE.INFO) return false;
  if (message.contentBlocks?.length !== 1 || message.contentBlocks[0].type !== CONTENT_BLOCK.TEXT) return false;
  return isLegacySpawnCompletion(message.contentBlocks[0].content ?? "");
}

/**
 * Messages a fold may absorb: routine completions, and mail from another
 * agent or run (spawn_send, send_to_run). Each stays readable, in order, in
 * the expanded body; an orchestrator receiving many reports reads as one fold
 * rather than a column of alternating folds and mail.
 *
 * What asks for attention stays its own row: a warning, mail carrying
 * attachments, a sub-agent's failure or cancellation, and a wait's result
 * (what the chat resumed on). The human's own messages carry no sender and
 * never fold.
 */
export function isFoldableActivityMessage(message: ActivityMessage): boolean {
  if (isRoutineActivityMessage(message)) return true;
  return isFoldableAgentMail(
    message.sender,
    message.displayStyle === DISPLAY_STYLE.WARNING,
    (message.attachments?.length ?? 0) > 0,
  );
}

/**
 * The saved messages with the in-flight ones: a streaming message replaces the
 * saved row of the same id in place, and a new one is appended. Callers sort
 * the result into display order (the SDK's sortMessagesForDisplay).
 */
export function mergeStreamingMessages<M extends { id: string }>(saved: M[], streaming: readonly M[]): M[] {
  if (streaming.length === 0) return saved;
  const merged = [...saved];
  const at = new Map(merged.map((message, index) => [message.id, index]));
  for (const message of streaming) {
    const index = at.get(message.id);
    if (index === undefined) {
      at.set(message.id, merged.length);
      merged.push(message);
    } else {
      merged[index] = message;
    }
  }
  return merged;
}
