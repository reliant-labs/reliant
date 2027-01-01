// Copyright (c) 2025 Reliant Labs

/**
 * Loads what a run's transcript needs before it renders (WORKFLOW_UI.md §4.2,
 * "Reuse, don't fork"): the chat, its project and worktree selected in the
 * stores ChatContainer reads, and the live update stream connected.
 *
 * The update stream normally connects from ModernApp once chats have loaded.
 * A run opened cold — a pasted link, a notification, a refresh — never mounts
 * ModernApp, and nothing else on the way here reads the chat list, so this
 * reads it and connects (goLive). Connecting twice is a no-op.
 */

import { useEffect, useState, type ReactNode } from "react";
import { Code, ConnectError } from "@connectrpc/connect";

import type { Chat } from "@/api/client";
import { useChatStore } from "@/store/chatStore";
import { useGlobalUpdatesStore } from "@/store/globalUpdatesStore";
import { loadRunContext, RunProjectUnavailableError } from "./loadRunContext";

export type RunLoadState =
  | { status: "loading" }
  | { status: "ready"; chat: Chat }
  | { status: "not_found" }
  | { status: "error"; message: string; retry: () => void };

const LIST_RETRY_MS = 2_000;
const LIST_RETRY_MAX_MS = 30_000;

/**
 * The stream resumes from the chat list's sequence, so the list is read first.
 * A failed read is retried, and the stream is held until it succeeds: a failed
 * read still marks the list loaded, and connecting then would replay the
 * person's whole history. Then the chat is read again: a run that isn't adopted
 * is in no list, so nothing else says whether it is working (the Stop button).
 */
async function goLive(chatId: string, signal: AbortSignal): Promise<void> {
  const resumable = () => useChatStore.getState().hasLoaded && useGlobalUpdatesStore.getState().lastSequence > 0;
  if (!resumable()) {
    const hold = (awaitingResumePoint: boolean) => useGlobalUpdatesStore.setState({ awaitingResumePoint });
    // Leaving the page releases it: the next screen connects as it always did.
    const release = () => hold(false);
    signal.addEventListener("abort", release, { once: true });
    hold(true);
    for (let wait = LIST_RETRY_MS; ; wait = Math.min(wait * 2, LIST_RETRY_MAX_MS)) {
      await useChatStore.getState().loadChats();
      if (signal.aborted) return;
      // No error and no sequence is an account with nothing to replay.
      if (resumable() || !useChatStore.getState().error) break;
      await new Promise((resolve) => setTimeout(resolve, wait));
      if (signal.aborted) return;
    }
    signal.removeEventListener("abort", release);
    release();
  }
  useGlobalUpdatesStore.getState().connect();
  await useChatStore.getState().checkChatStatus(chatId);
}

export function useRunRoute(chatId: string): RunLoadState {
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<RunLoadState>({ status: "loading" });

  useEffect(() => {
    const controller = new AbortController();
    setState({ status: "loading" });
    loadRunContext(chatId, controller.signal)
      .then((chat) => {
        if (controller.signal.aborted) return;
        setState({ status: "ready", chat });
        void goLive(chat.id, controller.signal);
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        if (
          (error instanceof ConnectError && (error.code === Code.NotFound || error.code === Code.PermissionDenied)) ||
          error instanceof RunProjectUnavailableError
        ) {
          setState({ status: "not_found" });
          return;
        }
        setState({
          status: "error",
          message: error instanceof Error ? error.message : String(error),
          retry: () => setAttempt((n) => n + 1),
        });
      });
    return () => {
      controller.abort();
    };
  }, [chatId, attempt]);

  return state;
}

/** Render-prop form, for hosts that only need the ready chat. */
export function RunRouteLoader({
  chatId,
  fallback,
  children,
}: {
  chatId: string;
  fallback: (state: Exclude<RunLoadState, { status: "ready" }>) => ReactNode;
  children: (chat: Chat) => ReactNode;
}) {
  const state = useRunRoute(chatId);
  return <>{state.status === "ready" ? children(state.chat) : fallback(state)}</>;
}
