// Copyright (c) 2026 Reliant Labs

/**
 * The `shared-with-you` overlay: other people's chats in the chat list. Alex
 * was invited to three of them ("Shared with you"): one to reply to, one to
 * read, and one of a project Alex cannot see, which names no project. Two
 * more are shared with the whole org.
 */
import { ChatAccessLevel, type Chat } from "@/gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import { SharingService } from "@/gen/reliant/v1/sharing_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { serve } from "../handlers/serve";
import { DEMO_ORG, HOUR, MINUTE } from "../shopStory";
import { chat } from "../workspace";

function other(o: { id: string; title: string; owner: string; ago: number; level: ChatAccessLevel; shared?: boolean; projectHidden?: boolean }): Chat {
  const c = chat({ id: o.id, title: o.title, ago: o.ago });
  c.userId = o.owner;
  c.orgId = DEMO_ORG;
  c.viewerAccess = true;
  c.accessLevel = o.level;
  c.worktreeId = undefined;
  c.worktree = undefined;
  c.activeDaemonId = undefined;
  c.visibility = o.shared ? ResourceVisibility.ORG : ResourceVisibility.PRIVATE;
  if (o.projectHidden) {
    c.projectId = "";
    c.appName = undefined;
  }
  return c;
}

const invited = (): Chat[] => [
  other({ id: "shop-invited-reply", title: "Fix the cent rounding in cart totals", owner: "user-jon", ago: 18 * MINUTE, level: ChatAccessLevel.REPLY }),
  other({ id: "shop-invited-view", title: "Plan the tax rate import", owner: "user-maya", ago: 3 * HOUR, level: ChatAccessLevel.VIEW }),
  other({ id: "shop-invited-private", title: "Draft the pricing page copy for the spring launch", owner: "user-maya", ago: 26 * HOUR, level: ChatAccessLevel.VIEW, projectHidden: true }),
];

const shared = (): Chat[] => [
  other({ id: "shop-shared-1", title: "Why is checkout slow on mobile?", owner: "user-jon", ago: 40 * MINUTE, level: ChatAccessLevel.VIEW, shared: true }),
  other({ id: "shop-shared-2", title: "Release notes for 2.4", owner: "user-maya", ago: 5 * HOUR, level: ChatAccessLevel.VIEW, shared: true }),
];

export function sharedWithYouOverlay(): FixturePack {
  return defineFixturePack({
    name: "shared-with-you",
    scenario: serve(SharingService, {
      listChatsGrantedToMe: () => ({ chats: invited() }),
      listSharedChats: () => ({ chats: shared() }),
    }),
  });
}
