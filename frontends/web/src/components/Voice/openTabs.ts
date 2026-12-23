// Copyright (c) 2026 Reliant Labs

/** Whether a chat is on screen in another tab of this browser. Another device is not known here. */

import { isPageOfChat } from "./callPage";

const CHANNEL = "reliant-voice-open-chats";
const ANSWER_WITHIN_MS = 250;

type Asked = { ask: string } | { open: string };

const channel = () => (typeof BroadcastChannel === "undefined" ? null : new BroadcastChannel(CHANNEL));

/** Answers other tabs for this one, whose page is `pathname()`. Returns the stop. */
export function answerForThisTab(pathname: () => string): () => void {
  const bc = channel();
  if (!bc) return () => undefined;
  bc.onmessage = (ev: MessageEvent<Asked>) => {
    if ("ask" in ev.data && isPageOfChat(pathname(), ev.data.ask)) bc.postMessage({ open: ev.data.ask } satisfies Asked);
  };
  return () => bc.close();
}

export async function openInAnotherTab(chatId: string): Promise<boolean> {
  const bc = channel();
  if (!bc) return false;
  try {
    return await new Promise<boolean>((resolve) => {
      const timer = setTimeout(() => resolve(false), ANSWER_WITHIN_MS);
      bc.onmessage = (ev: MessageEvent<Asked>) => {
        if (!("open" in ev.data) || ev.data.open !== chatId) return;
        clearTimeout(timer);
        resolve(true);
      };
      bc.postMessage({ ask: chatId } satisfies Asked);
    });
  } finally {
    bc.close();
  }
}
