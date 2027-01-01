/**
 * Interleaved-thread ordering: which messages a transcript lists, in what
 * order, and where another thread starts or changes hands. Web and native both
 * call this over messages already in canonical (chat-global seq) order.
 */
import { DISPLAY_STYLE, isBlankAssistantMessage, MESSAGE_ROLE, type TranscriptSource } from "./transcript-message";
import type { TranscriptPolicy } from "./transcript-policy";

/** What the client knows about one thread. */
export interface TranscriptThread {
  isMain: boolean;
  /** A sub-agent started by the spawn tool. */
  isSpawn: boolean;
}

/** A message with no thread is the main thread's, whose id is the chat id. */
export function messageThread(message: { thread?: string }, chatId: string): string {
  return message.thread || chatId;
}

export function transcriptEntries<M extends TranscriptSource & { workflowId?: string }, T extends TranscriptThread, I>(
  messages: readonly M[],
  opts: {
    chatId: string;
    policy: Pick<TranscriptPolicy, "unclassifiedThreads" | "inlineEvents">;
    /** Undefined: nothing the client holds says what kind of thread this is. */
    threadOf: (thread: string) => T | undefined;
    /** Take sub-agents' transcripts out; their work is reached from the spawn row. */
    collapseSpawns: boolean;
    /** The thread filter. Default: every thread. */
    isVisible?: (thread: string) => boolean;
    message: (message: M, thread: string, info: T) => I;
    /** The first message of a thread other than the main one. */
    threadStart?: (info: T, thread: string) => I;
    /** The thread's workflow changed at this message. */
    handoff?: (info: T, message: M & { workflowId: string }) => I;
    /**
     * Rows that are not messages (errors, info, run outputs), placed by time in
     * the order given. One that `waitsForHistory` and is older than everything
     * loaded is left out while older pages remain: it belongs among messages
     * not fetched yet, and takes its place when that page lands.
     */
    events?: ReadonlyArray<{ row: I; waitsForHistory?: boolean }>;
    timeOf?: (row: I) => string | undefined;
    hasOlderMessages?: boolean;
  },
): I[] {
  const { chatId, policy, threadOf, collapseSpawns, isVisible, events = [], timeOf, hasOlderMessages = false } = opts;
  const threadStart = policy.inlineEvents ? opts.threadStart : undefined;
  const handoff = policy.inlineEvents ? opts.handoff : undefined;
  const entries: I[] = [];
  const started = new Set<string>();
  const workflowByThread = new Map<string, string>();
  const answered = new Set<string>();

  for (const msg of messages) {
    // A tool message carries results only; they are read into the calls.
    if (msg.role === MESSAGE_ROLE.TOOL) continue;

    const thread = messageThread(msg, chatId);
    if (isVisible && !isVisible(thread)) continue;

    let info = threadOf(thread);
    if (!info) {
      if (policy.unclassifiedThreads === "omit") continue;
      info = { isMain: thread === chatId, isSpawn: false } as T;
    }
    if (info.isSpawn && collapseSpawns) continue;

    let justStarted = false;
    if (!info.isMain && !started.has(thread)) {
      started.add(thread);
      justStarted = true;
      if (threadStart) entries.push(threadStart(info, thread));
    }

    // A handoff is a changed workflow on one thread: not at the thread's start
    // (the divider already names it) and, off the main thread, only once it
    // has answered (setup messages come first).
    const workflowId = msg.workflowId;
    const lastWorkflowId = workflowByThread.get(thread);
    if (
      handoff &&
      workflowId &&
      lastWorkflowId &&
      workflowId !== lastWorkflowId &&
      !justStarted &&
      (info.isMain || answered.has(thread))
    ) {
      entries.push(handoff(info, msg as M & { workflowId: string }));
    }
    if (workflowId) workflowByThread.set(thread, workflowId);
    if (msg.role === MESSAGE_ROLE.ASSISTANT) answered.add(thread);

    // Hidden messages are context for the model only; an empty assistant row
    // has nothing to draw.
    if (msg.displayStyle === DISPLAY_STYLE.HIDDEN || isBlankAssistantMessage(msg)) continue;

    entries.push(opts.message(msg, thread, info));
  }
  if (!policy.inlineEvents || !timeOf) return entries;
  // After the last row at or before it, so rows that arrive after one message
  // keep their own order.
  const time = (row: I) => new Date(timeOf(row) ?? "").getTime();
  for (const { row, waitsForHistory } of events) {
    const at = time(row);
    let index = entries.length;
    while (index > 0 && !(time(entries[index - 1]) <= at)) index--;
    if (index === 0 && waitsForHistory && hasOlderMessages && entries.length > 0) continue;
    entries.splice(index, 0, row);
  }
  return entries;
}

/** The main thread ships under three encodings: the chat id, "0" and empty. */
export function isMainThread(thread: string | undefined, chatId: string): boolean {
  return !thread || thread === chatId || thread === "0";
}

/** Whether a thread is on screen under the thread filter. No selection: all are. */
export function createThreadVisibilityCheck(
  chatId: string,
  selectedThreads: ReadonlySet<string> | null | undefined,
): (thread: string | undefined) => boolean {
  const showAll = !selectedThreads || selectedThreads.size === 0;
  return (thread) => {
    const effective = thread || chatId;
    if (showAll || selectedThreads.has(effective)) return true;
    return isMainThread(effective, chatId) && (selectedThreads.has(chatId) || selectedThreads.has("0") || selectedThreads.has(""));
  };
}
