// Copyright (c) 2025 Reliant Labs

/**
 * The projects an existing chat works in — its primary (Chat.project_id) and
 * the projects beside it — READ-ONLY (ChatService.ListChatProjects), for the
 * composer's scope line (Chat/ChatScopeStrip).
 *
 * A chat's projects are chosen once, when it starts: one project, or a
 * project group whose members are snapshotted beside the primary
 * (lib/chatScope.ts; owner, 2026-11-29). A chat started before groups may
 * have projects attached one by one (StartChat.attached_project_ids,
 * AttachProjectToChat, both deprecated and kept for older clients): it still
 * shows them, as its projects, and nothing here changes them.
 *
 * An older server does not serve ListChatProjects (Unimplemented): the chat
 * then shows its primary project only, with no error, and the transport does
 * not take it for version skew (api/rpcErrorPolicy PROBED_PROCEDURES).
 */

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import type { ChatProject } from "@/gen/reliant/v1/chat_pb";
import { shouldRetryQuery } from "@/lib/queryRetry";
import type { Chat } from "@/types/chat";

import { chatServiceQueries } from "./chat-service-hooks_gen";

/** A project of the chat. */
export interface ChatProjectModel {
  projectId: string;
  name: string;
  /** The chat's own project: listed first. */
  primary: boolean;
}

export interface ChatProjectsView {
  /** The primary first, then the projects beside it; [] until known. */
  projects: ChatProjectModel[];
  /** The group the chat was started on (Chat.project_group_id), for display. */
  groupId?: string;
}

function isUnimplemented(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.Unimplemented;
}

type ChatLike = Pick<Chat, "id" | "projectId" | "noMachine" | "viewerAccess" | "projectGroupId">;

/**
 * The chat's projects. A viewer of a shared chat and a chat with no machine
 * read nothing (a chat with no machine has no projects beside its own).
 */
export function useChatProjects(chat: ChatLike | undefined): ChatProjectsView {
  const chatId = chat?.id ?? "";
  const eligible = !!chat && !chat.viewerAccess && !chat.noMachine;
  const query = useQuery({
    ...chatServiceQueries.listChatProjects({ chatId }),
    enabled: eligible,
    retry: (count, error) => !isUnimplemented(error) && shouldRetryQuery(count, error),
  });
  const list = useMemo((): readonly ChatProject[] => query.data?.projects ?? [], [query.data]);
  const projects = useMemo(
    (): ChatProjectModel[] => list.map((p) => ({ projectId: p.projectId, name: p.name, primary: p.primary })),
    [list],
  );
  return { projects, groupId: chat?.projectGroupId || undefined };
}
