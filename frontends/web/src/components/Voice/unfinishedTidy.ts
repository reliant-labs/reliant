// Copyright (c) 2026 Reliant Labs

/**
 * The empty chats this device was putting away (emptyChat.ts) when its page
 * closed. The next page load finishes the job, with the same checks and once
 * per chat: whatever then keeps a chat keeps it for good.
 */

export interface UnfinishedTidy {
  id: string;
  /** The name the call gave the chat. */
  title: string;
  /** Whose chat it is: another account on this device leaves it alone. */
  user: string;
}

const KEY = "reliant-voice-unfinished-tidy";

function read(): UnfinishedTidy[] {
  try {
    const kept: unknown = JSON.parse(localStorage.getItem(KEY) ?? "[]");
    return Array.isArray(kept) ? kept.filter((e): e is UnfinishedTidy => [e?.id, e?.title, e?.user].every((v) => typeof v === "string")) : [];
  } catch {
    return [];
  }
}

function write(entries: UnfinishedTidy[]): void {
  try {
    if (entries.length > 0) localStorage.setItem(KEY, JSON.stringify(entries));
    else localStorage.removeItem(KEY);
  } catch {
    // No storage: a chat whose page closes too soon stays in the sidebar.
  }
}

const forget = (id: string) => write(read().filter((e) => e.id !== id));

export const hasUnfinishedTidy = () => read().length > 0;

/** Runs `tidy` for a chat, remembered on this device until it is done. */
export async function remembered<T>(entry: UnfinishedTidy, tidy: () => Promise<T>): Promise<T> {
  write([...read().filter((e) => e.id !== entry.id), entry]);
  try {
    return await tidy();
  } finally {
    forget(entry.id);
  }
}

/** Finishes what earlier pages left of `user`'s, one chat after the other. */
export async function finishTidying(user: string, tidy: (entry: UnfinishedTidy) => Promise<unknown>): Promise<void> {
  for (const entry of read().filter((e) => e.user === user)) {
    await tidy(entry).catch(() => undefined);
    forget(entry.id);
  }
}
