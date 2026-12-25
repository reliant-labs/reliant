// Copyright (c) 2026 Reliant Labs

/**
 * What must be saved into a chat before a message is sent to it. A voice call
 * registers here (Voice/voiceCallStore.ts): lines said on the call reach the
 * chat's agent with the next message, so they are written first. Every send
 * waits on it (hooks/chat-actions.ts), whichever surface sends.
 */

type BeforeSend = (chatId: string) => Promise<void>;

const steps = new Set<BeforeSend>();
/** A write that hangs must not hold the person's message. */
const AT_MOST_MS = 5_000;

export function onBeforeChatSend(step: BeforeSend): () => void {
  steps.add(step);
  return () => steps.delete(step);
}

export async function beforeChatSend(chatId: string): Promise<void> {
  if (steps.size === 0) return;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<void>((resolve) => {
    timer = setTimeout(resolve, AT_MOST_MS);
  });
  await Promise.race([Promise.all([...steps].map((step) => step(chatId).catch(() => undefined))), late]);
  clearTimeout(timer);
}
