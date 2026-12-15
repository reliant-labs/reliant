// Copyright (c) 2026 Reliant Labs

/**
 * WHAT A NEW CHAT IS STARTED ON: one project, or one project group (owner,
 * 2026-11-29). The ad-hoc choice of several projects is gone from the UI; a
 * person who wants a different set of repos makes a group.
 *
 *   project  StartChat names project_id; the chat works in that project.
 *   group    StartChat names project_group_id. The server resolves the
 *            group's members for the caller, picks the primary (the first
 *            member, in group order, unless the request names one) and
 *            attaches the rest, SNAPSHOTTED: editing the group later never
 *            changes the chat.
 *
 * Every member must be checked out on the chat's machine, or be cloned there
 * first (the AttachProjectToChat rules): a repository is cloned (also one
 * with no checkout recorded anywhere: groupMemberCheckout), and a plain
 * folder on another machine cannot be (lib/projectPlacement.ts).
 *
 * Pure: no React, no RPCs.
 */

import { canSetUpElsewhere, projectPlacement, type InstallRow } from "./projectPlacement";
import type { ScopeGroup } from "./projectGroups";

export type ChatScope = { kind: "project"; projectId: string } | { kind: "group"; groupId: string };

/**
 * A project on the chat's machine, as the scope picker labels it:
 *   checked_out       its checkout is there
 *   cloning           a clone onto it is landing
 *   will_clone        not there (or its clone failed), and it is a repository: cloned on send
 *   folder_elsewhere  not there, and a plain folder elsewhere: it cannot be
 *   unknown           no machine yet, or no checkout recorded anywhere (the server decides)
 */
export type MemberCheckout = "checked_out" | "cloning" | "will_clone" | "folder_elsewhere" | "unknown";

export interface ScopeProject {
  id: string;
  name: string;
  remote_url?: string;
}

export function memberCheckout(
  installs: ReadonlyArray<InstallRow>,
  project: ScopeProject,
  daemonId: string | undefined,
): MemberCheckout {
  if (!daemonId) return "unknown";
  const placement = projectPlacement(installs, project.id);
  if (!placement.known) return "unknown";
  const state = placement.stateOn(daemonId);
  if (state === "ready") return "checked_out";
  if (state === "setting_up") return "cloning";
  return canSetUpElsewhere(project) ? "will_clone" : "folder_elsewhere";
}

/**
 * A member of a group chat on the chat's machine. As memberCheckout, except
 * that a repository with no checkout recorded anywhere is cloned there too:
 * StartChat attaches each member only where it is checked out
 * (AttachProjectToChat, projectcheckout.On), whatever is recorded elsewhere,
 * so for a group member "the server decides" is always a refusal. Only a
 * plain folder with no record stays unknown: nothing can put it there.
 */
export function groupMemberCheckout(
  installs: ReadonlyArray<InstallRow>,
  project: ScopeProject,
  daemonId: string | undefined,
): MemberCheckout {
  const checkout = memberCheckout(installs, project, daemonId);
  return checkout === "unknown" && daemonId && canSetUpElsewhere(project) ? "will_clone" : checkout;
}

export interface CheckoutLabel {
  text: string;
  /** "ok" renders with the success check; "muted" is plain. */
  tone: "ok" | "muted";
  /** The scope cannot be started on this machine. */
  blocked: boolean;
}

/** One project's row label in the picker. */
export function projectCheckoutLabel(checkout: MemberCheckout): CheckoutLabel {
  switch (checkout) {
    case "checked_out":
      return { text: "Checked out", tone: "ok", blocked: false };
    case "cloning":
      return { text: "Being cloned", tone: "muted", blocked: false };
    case "will_clone":
      return { text: "Will be cloned", tone: "muted", blocked: false };
    case "folder_elsewhere":
      return { text: "Folder elsewhere", tone: "muted", blocked: true };
    default:
      return { text: "", tone: "muted", blocked: false };
  }
}

export interface ScopeMember extends ScopeProject {
  checkout: MemberCheckout;
}

/** A group's row label in the picker: what starting a chat on it does to the machine. */
export function groupCheckoutLabel(members: ReadonlyArray<ScopeMember>): CheckoutLabel {
  if (members.length === 0) return { text: "No projects you can work in", tone: "muted", blocked: true };
  const stuck = members.filter((m) => m.checkout === "folder_elsewhere");
  if (stuck.length > 0) {
    return {
      text: stuck.length === 1 ? `${stuck[0].name} is a folder elsewhere` : `${stuck.length} are folders elsewhere`,
      tone: "muted",
      blocked: true,
    };
  }
  const cloned = members.filter((m) => m.checkout === "will_clone" || m.checkout === "cloning");
  if (cloned.length === 1) return { text: `${cloned[0].name} will be cloned`, tone: "muted", blocked: false };
  if (cloned.length > 1) return { text: `${cloned.length} will be cloned`, tone: "muted", blocked: false };
  if (members.every((m) => m.checkout === "checked_out")) return { text: "All checked out", tone: "ok", blocked: false };
  return { text: "", tone: "muted", blocked: false };
}

/** The group's members the caller can see, in group order (names from `projects`; an unknown id is left out). */
export function groupMembers<P extends ScopeProject>(group: Pick<ScopeGroup, "memberIds">, projects: ReadonlyArray<P>): P[] {
  const out: P[] = [];
  for (const id of group.memberIds) {
    const project = projects.find((p) => p.id === id);
    if (project && !out.includes(project)) out.push(project);
  }
  return out;
}

/** "a", "a and b", "a, b and c". */
export function listOfNames(names: ReadonlyArray<string>): string {
  if (names.length <= 1) return names[0] ?? "";
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

/**
 * The scope a new chat starts on by default: the shell's (owner, 2026-11-29).
 * A group when the shell is on one that holds a project the person can work
 * in, else the current project. `groups` undefined: not read yet, so a shell
 * group is trusted until the list says otherwise.
 */
export function defaultChatScope(options: {
  shellGroupId: string | null | undefined;
  groups: ReadonlyArray<Pick<ScopeGroup, "id" | "memberIds">> | undefined;
  projectId: string | null | undefined;
}): ChatScope | null {
  const { shellGroupId, groups, projectId } = options;
  if (shellGroupId) {
    const group = groups?.find((g) => g.id === shellGroupId);
    if (!groups || (group && group.memberIds.length > 0)) return { kind: "group", groupId: shellGroupId };
  }
  return projectId ? { kind: "project", projectId } : null;
}
