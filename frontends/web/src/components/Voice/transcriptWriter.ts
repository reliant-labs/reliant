// Copyright (c) 2026 Reliant Labs

/**
 * Saves a call's spoken turns into its voice chat as transcript messages
 * (ChatService.AppendVoiceTranscript): rows the person reads in the chat,
 * which never start, wake or queue a run and which the chat's agent never
 * reads. Never SendMessage: that would hand every spoken sentence to the
 * delegate as a request.
 *
 * Turns are buffered and written in batches of at most 50, one write at a
 * time, in spoken order. A turn's client_turn_id is its transcript entry's
 * key (a UUID), so the saved row takes the live one's place in the timeline
 * (liveTranscript.ts), and a batch that failed is retried with the same ids and the
 * server saves nothing twice. `flush()` is awaited on hang-up.
 */

import type { Client } from "@connectrpc/connect";
import { VoiceSpeaker, type ChatService } from "../../gen/reliant/v1/chat_pb";

export interface TranscriptTurnInput {
  clientTurnId: string;
  speaker: "person" | "agent";
  text: string;
  cut: boolean;
}

/** Where turns go: AppendVoiceTranscript in the app, a fake in tests. */
export interface TranscriptSink {
  append(chatId: string, turns: TranscriptTurnInput[]): Promise<void>;
}

/** The app's sink: ChatService.AppendVoiceTranscript. */
export function chatTranscriptSink(chat: Pick<Client<typeof ChatService>, "appendVoiceTranscript">): TranscriptSink {
  return {
    async append(chatId, turns) {
      await chat.appendVoiceTranscript({
        chatId,
        turns: turns.map((t) => ({
          clientTurnId: t.clientTurnId,
          speaker: t.speaker === "person" ? VoiceSpeaker.PERSON : VoiceSpeaker.AGENT,
          text: t.text,
          cut: t.cut,
        })),
      });
    },
  };
}

/** The server's per-request limits (AppendVoiceTranscriptRequest validation). */
export const MAX_TURNS_PER_WRITE = 50;
export const MAX_TURN_CHARS = 8000;
/** Failed writes in a row after which buffered turns wait for the next turn or flush(). */
const MAX_BACKGROUND_RETRIES = 5;

export interface TranscriptWriterOptions {
  /** How long a finished turn waits for others to join its write. */
  batchMs?: number;
  /** After a failed write, how long before the next try. */
  retryMs?: number;
  newId?: () => string;
  onError?: (err: unknown) => void;
}

export class TranscriptWriter {
  private readonly sink: TranscriptSink;
  private readonly batchMs: number;
  private readonly retryMs: number;
  private readonly newId: () => string;
  private readonly onError?: (err: unknown) => void;
  private chatId: string | null = null;
  private buffer: TranscriptTurnInput[] = [];
  private writing: Promise<void> | null = null;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private failures = 0;

  constructor(sink: TranscriptSink, opts: TranscriptWriterOptions = {}) {
    this.sink = sink;
    this.batchMs = opts.batchMs ?? 400;
    this.retryMs = opts.retryMs ?? 3000;
    this.newId = opts.newId ?? (() => crypto.randomUUID());
    this.onError = opts.onError;
  }

  /** The chat the turns go to; turns buffered before it is known wait for it. */
  setChat(chatId: string): void {
    this.chatId = chatId;
    this.schedule(0);
  }

  add(turn: { key?: string; speaker: "person" | "agent"; text: string; cut: boolean }): void {
    const text = turn.text.trim().slice(0, MAX_TURN_CHARS);
    if (!text) return;
    this.buffer.push({ clientTurnId: turn.key ?? this.newId(), speaker: turn.speaker, text, cut: turn.speaker === "agent" && turn.cut });
    this.failures = 0;
    this.schedule(this.batchMs);
  }

  /** Turns not yet saved. */
  pending(): number {
    return this.buffer.length;
  }

  /** Writes everything buffered now; resolves when it is saved (or a write failed). */
  async flush(): Promise<void> {
    if (this.timer) clearTimeout(this.timer);
    this.timer = null;
    // A write in flight first, then whatever arrived meanwhile.
    for (let i = 0; i < 20 && (this.writing || this.buffer.length > 0); i++) {
      if (this.writing) await this.writing;
      else if (!(await this.writeOnce())) return;
    }
  }

  private schedule(ms: number): void {
    // Without a chat there is nowhere to write: setChat schedules the write.
    if (this.timer || this.writing || !this.chatId || this.buffer.length === 0) return;
    this.timer = setTimeout(() => {
      this.timer = null;
      void this.writeOnce().then((ok) => {
        this.failures = ok ? 0 : this.failures + 1;
        // A write that keeps failing stops retrying on its own; flush() still tries.
        if (this.buffer.length > 0 && this.failures < MAX_BACKGROUND_RETRIES) this.schedule(ok ? 0 : this.retryMs);
      });
    }, ms);
  }

  /** One write of the oldest turns; false when it failed (they stay buffered). */
  private async writeOnce(): Promise<boolean> {
    if (this.writing || !this.chatId || this.buffer.length === 0) return true;
    const batch = this.buffer.slice(0, MAX_TURNS_PER_WRITE);
    let ok = true;
    this.writing = this.sink.append(this.chatId, batch).then(
      () => {
        this.buffer.splice(0, batch.length);
      },
      (err: unknown) => {
        ok = false;
        this.onError?.(err);
      },
    );
    try {
      await this.writing;
    } finally {
      this.writing = null;
    }
    return ok;
  }
}
