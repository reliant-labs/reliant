// Copyright (c) 2026 Reliant Labs

/** Who else can read the call's chat, as the server tells it. */

import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { ResourceVisibility } from "../../../gen/reliant/v1/common_pb";
import { readChatAudience, type AudienceClients } from "../chatAudience";

const ask = (visibility: ResourceVisibility, members: () => Promise<{ memberCount: number }>) =>
  readChatAudience({ chat: { getChat: async () => ({ chat: { visibility } }) }, sharing: { listChatMembers: members } } as unknown as AudienceClients, "c1");

describe("readChatAudience", () => {
  it("is the organization, some people, or no one", async () => {
    expect(await ask(ResourceVisibility.ORG, async () => ({ memberCount: 2 }))).toBe("org");
    expect(await ask(ResourceVisibility.PRIVATE, async () => ({ memberCount: 1 }))).toBe("people");
    expect(await ask(ResourceVisibility.PRIVATE, async () => ({ memberCount: 0 }))).toBeNull();
  });

  it("a server without per-person sharing has no members; any other failure is not an answer", async () => {
    expect(await ask(ResourceVisibility.PRIVATE, () => Promise.reject(new ConnectError("no", Code.Unimplemented)))).toBeNull();
    await expect(ask(ResourceVisibility.PRIVATE, () => Promise.reject(new ConnectError("down", Code.Unavailable)))).rejects.toThrow("down");
  });
});
