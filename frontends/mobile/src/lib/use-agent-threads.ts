import { useQuery } from "@tanstack/react-query";
import { useCallback, useState } from "react";

import type { WorkflowExecution } from "../gen/reliant/v1/chat_pb";
import { chats } from "./chats";

/** A sub-agent's thread, and what it was called where it was tapped. */
export type AgentRef = { id: string; name: string };
type OpenThread = AgentRef & {
  /** Opened from a list of agents, which doesn't say what started this one. */
  listed?: boolean;
};
export type OpenAgentThread = (agent: AgentRef, options?: { listed?: boolean }) => void;

const NONE: OpenThread[] = [];

/** The nearest agent above a thread, or undefined when the chat itself started it. */
export function startingAgent(
  roots: readonly WorkflowExecution[],
  threadId: string,
): AgentRef | undefined {
  const threads = new Map<string, { run: WorkflowExecution; parent?: string }>();
  const visit = (run: WorkflowExecution, above?: string) => {
    if (!threads.has(run.thread))
      threads.set(run.thread, {
        run,
        parent: run.parentThread || (above === run.thread ? undefined : above),
      });
    for (const child of run.children) visit(child, run.thread);
  };
  for (const root of roots) visit(root);
  const seen = new Set([threadId]);
  for (let id = threads.get(threadId)?.parent; id && !seen.has(id); id = threads.get(id)?.parent) {
    seen.add(id);
    const run = threads.get(id)?.run;
    if (run?.origin === "spawn") return { id, name: run.threadTitle || "Sub-agent" };
  }
  return undefined;
}

/**
 * Which sub-agents' threads are open over a chat, outermost first, and where
 * Back goes: to the agent that started this one, then to the chat.
 *
 * `chatId` is the chat on screen. Leaving it closes its threads.
 */
export function useAgentThreads(chatId: string | undefined) {
  const [open, setOpen] = useState<{ chatId: string; path: OpenThread[] }>();
  if (open && open.chatId !== chatId) setOpen(undefined);
  const path = open && open.chatId === chatId ? open.path : NONE;
  const current = path.at(-1);
  const lookup = path.length === 1 && current?.listed ? current.id : undefined;
  const started = useQuery({
    queryKey: ["agent-started-by", chatId, lookup],
    enabled: !!chatId && !!lookup,
    staleTime: Infinity,
    queryFn: async ({ signal }) => {
      const { allRootWorkflows } = await chats.getWorkflowExecutions({ chatId }, { signal });
      return startingAgent(allRootWorkflows, lookup!) ?? null;
    },
  });
  // Until the answer comes, or without one, Back goes to the chat.
  const parent: AgentRef | undefined = path.at(-2) ?? (lookup ? started.data : null) ?? undefined;

  const openThread = useCallback<OpenAgentThread>(
    ({ id, name }, { listed } = {}) => {
      if (!chatId) return;
      setOpen((now) => {
        const above = !listed && now?.chatId === chatId ? now.path : NONE;
        const at = above.findIndex((thread) => thread.id === id);
        return {
          chatId,
          path: at < 0 ? [...above, { id, name, listed }] : above.slice(0, at + 1),
        };
      });
    },
    [chatId],
  );
  const close = useCallback(() => setOpen(undefined), []);
  const back = useCallback(
    () =>
      setOpen((now) => {
        if (!now) return now;
        if (now.path.length > 1) return { ...now, path: now.path.slice(0, -1) };
        return parent ? { ...now, path: [{ ...parent, listed: true }] } : undefined;
      }),
    [parent],
  );
  return { path, parent, openThread, back, close };
}
