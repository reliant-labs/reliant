// Copyright (c) 2026 Reliant Labs

/**
 * Who besides the person can read a chat. What is said on a call is saved in
 * its chat, so in one that others read the call looks nothing up in the
 * person's mail, calendar, Slack or other chats (lightTools.ts), and says who
 * reads it before it starts (SharedCallNotice.tsx).
 */

import { Code, ConnectError, type Client } from "@connectrpc/connect";
import type { ChatService } from "../../gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../../gen/reliant/v1/common_pb";
import type { SharingService } from "../../gen/reliant/v1/sharing_pb";

/** Shared with the chat's organization, with some people, or (null) with no one. */
export type ChatAudience = "org" | "people" | null;

export interface AudienceClients {
  chat: Pick<Client<typeof ChatService>, "getChat">;
  sharing: Pick<Client<typeof SharingService>, "listChatMembers">;
}

const RPC = { timeoutMs: 4_000 };

/** Reads it from the server: the chat may have been shared from another device. */
export async function readChatAudience(clients: AudienceClients, chatId: string): Promise<ChatAudience> {
  const [res, members] = await Promise.all([
    clients.chat.getChat({ chatId }, RPC),
    clients.sharing.listChatMembers({ chatId }, RPC).then(
      (m) => m.memberCount,
      (err: unknown) => {
        // A server without per-person sharing has no members to tell of.
        if (err instanceof ConnectError && err.code === Code.Unimplemented) return 0;
        throw err;
      },
    ),
  ]);
  if (!res.chat) throw new Error("the chat could not be read");
  if (res.chat.visibility === ResourceVisibility.ORG) return "org";
  return members > 0 ? "people" : null;
}
