// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY voice front-agent prototype: watches the chats this call started
 * and says when one finishes, asks a question or fails, so the agent can
 * speak it unprompted (InjectAgentMessage).
 *
 * Polls GetChat every few seconds per watched chat. The app's user stream
 * (StreamingService.StreamUserUpdates) already carries these transitions; a
 * second consumer of it is the production shape, but polling a handful of
 * chats keeps the prototype independent of the chat store.
 */

import { ChatActivity } from "../../gen/reliant/v1/chat_pb";
import { latestMessages, questionText, type VoiceToolClients } from "./voiceTools";

export type ChatNews =
  | { kind: "finished"; chatId: string; title: string; summary: string }
  | { kind: "question"; chatId: string; title: string; question: string }
  | { kind: "error"; chatId: string; title: string };

/** What the agent says for a piece of news. */
export function narration(news: ChatNews): string {
  switch (news.kind) {
    case "finished":
      return news.summary
        ? `Quick update: the chat "${news.title}" just finished. ${news.summary}`
        : `Quick update: the chat "${news.title}" just finished.`;
    case "question":
      return `The chat "${news.title}" has a question for you: ${news.question}`;
    case "error":
      return `Heads up: the chat "${news.title}" stopped on an error. It's worth a look in the app.`;
  }
}

/** The first sentence or two of a reply, short enough to say. */
export function spokenSummary(text: string, max = 220): string {
  const flat = text.replace(/[`*#>_]/g, "").replace(/\s+/g, " ").trim();
  if (flat.length <= max) return flat;
  const cut = flat.slice(0, max);
  const end = Math.max(cut.lastIndexOf(". "), cut.lastIndexOf("? "), cut.lastIndexOf("! "));
  return end > 40 ? cut.slice(0, end + 1) : `${cut.slice(0, cut.lastIndexOf(" "))}…`;
}

interface Watched {
  id: string;
  title: string;
  last: ChatActivity | null;
  sawWork: boolean;
}

export function createChatWatcher(
  clients: Pick<VoiceToolClients, "chat" | "questions">,
  onNews: (news: ChatNews) => void,
  opts: { intervalMs?: number; setTimer?: typeof setInterval; clearTimer?: typeof clearInterval } = {},
) {
  const watched = new Map<string, Watched>();
  const setTimer = opts.setTimer ?? setInterval;
  const clearTimer = opts.clearTimer ?? clearInterval;
  let timer: ReturnType<typeof setInterval> | null = null;
  let polling = false;

  async function pollOne(w: Watched): Promise<void> {
    const res = await clients.chat.getChat({ chatId: w.id });
    const chat = res.chat;
    if (!chat) return;
    if (chat.title) w.title = chat.title;
    const now = chat.activity;
    const prev = w.last;
    w.last = now;
    if (now === ChatActivity.RUNNING || now === ChatActivity.WAITING_FOR_DAEMON) {
      w.sawWork = true;
      return;
    }
    if (prev === now) return;
    if (now === ChatActivity.AWAITING_INPUT) {
      const q = await clients.questions.listPendingQuestions({ chatId: w.id });
      const text = q.questions.map(questionText).join(" Also: ");
      onNews({ kind: "question", chatId: w.id, title: w.title, question: text || "it is waiting for your answer in the app." });
      return;
    }
    if (now === ChatActivity.ERROR) {
      onNews({ kind: "error", chatId: w.id, title: w.title });
      return;
    }
    // Idle after it worked: finished. A chat seen idle before it ever ran has
    // not started yet.
    if (now === ChatActivity.IDLE && (w.sawWork || prev === ChatActivity.AWAITING_INPUT)) {
      const msgs = await latestMessages(clients, w.id, 2);
      const lastReply = [...msgs].reverse().find((m) => m.role === "assistant");
      onNews({ kind: "finished", chatId: w.id, title: w.title, summary: lastReply ? spokenSummary(lastReply.text) : "" });
    }
  }

  async function pollAll(): Promise<void> {
    if (polling) return;
    polling = true;
    try {
      for (const w of watched.values()) {
        try {
          await pollOne(w);
        } catch {
          // A failed poll is retried on the next tick.
        }
      }
    } finally {
      polling = false;
    }
  }

  return {
    watch(chat: { id: string; title: string }) {
      if (!watched.has(chat.id)) watched.set(chat.id, { id: chat.id, title: chat.title, last: null, sawWork: false });
      if (!timer) timer = setTimer(() => void pollAll(), opts.intervalMs ?? 3000);
    },
    /** One poll now (tests; also the first look after a start). */
    poll: pollAll,
    watching(): string[] {
      return [...watched.keys()];
    },
    stop() {
      if (timer) clearTimer(timer);
      timer = null;
      watched.clear();
    },
  };
}

export type ChatWatcher = ReturnType<typeof createChatWatcher>;
