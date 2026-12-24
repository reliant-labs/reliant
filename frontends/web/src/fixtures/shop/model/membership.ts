// Copyright (c) 2026 Reliant Labs

/**
 * Acme's membership trail (Settings › Members' history,
 * ActivityService/ListMembershipActivity): the roster account.ts lists, as
 * it came to be. jon founded the org 90 days ago and invited the others, each
 * of whom joined the day after; Alex joined 20 days ago as an admin, and
 * since invited sam, then revoked it. An invitation's target is the
 * invitation, labelled with the address it went to, as the server records it.
 */

import type { ActivityEvent } from "@/services/controlPlane/observability/activityApi";

import { DAY, DEMO_CAST, HOUR } from "../shopStory";
import { APP_USER } from "../user";

const member = { kind: "member" } as const;

/** Newest first. */
export function shopMembershipActivity(now: number): ActivityEvent[] {
  const [jon, maya, priya] = DEMO_CAST;
  const person = (p: { id: string; handle: string }) => ({ id: p.id, name: p.handle, kind: "user" as const });
  const alex = { id: APP_USER.id, name: APP_USER.name, kind: "user" as const };
  const event = (id: string, ago: number, actor: ActivityEvent["actor"], verb: string, target: { id: string; label?: string }, detail: Record<string, string> = {}, via = "console"): ActivityEvent => ({
    id: `member-${id}`,
    atMs: now - ago,
    actor,
    verb,
    target: { ...member, id: target.id, label: target.label ?? target.id },
    env: null,
    project: "",
    via,
    detail,
  });
  const events = [
    event("create", 90 * DAY, person(jon), "create_org", { id: jon.id, label: "Acme" }),
    event("invite-maya", 71 * DAY, person(jon), "invite", { id: "inv-maya", label: maya.email }, { role: "member" }),
    event("join-maya", 70 * DAY, person(maya), "join", { id: maya.id }, { role: "member" }),
    event("invite-priya", 51 * DAY, person(jon), "invite", { id: "inv-priya", label: priya.email }, { role: "member" }),
    event("join-priya", 50 * DAY, person(priya), "join", { id: priya.id }, { role: "member" }),
    event("invite-alex", 21 * DAY, person(jon), "invite", { id: "inv-alex", label: APP_USER.email }, { role: "admin" }, "cli"),
    event("join-alex", 20 * DAY, alex, "join", { id: APP_USER.id }, { role: "admin" }),
    event("grants-priya", 6 * DAY, alex, "set_grants", { id: priya.id }, { grants: "db:query" }),
    event("invite-sam", 2 * DAY, alex, "invite", { id: "inv-sam", label: "sam@example.com" }, { role: "member" }),
    event("revoke-sam", 3 * HOUR, alex, "revoke_invite", { id: "inv-sam", label: "sam@example.com" }),
  ];
  return events.sort((a, b) => b.atMs - a.atMs);
}
