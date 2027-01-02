// Copyright (c) 2026 Reliant Labs

/**
 * Starting a chat on a project group, for both composers (Chat/NewChatView and
 * the phone's Mobile/MobileNewChat): what holds the start, and the start
 * itself, which clones the group's missing projects onto the chat's machine
 * first.
 */

import { useState } from "react";

import { ProjectCheckoutState } from "@/gen/reliant/v1/filesystem_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { createProjectFromRepo, type Project, type useProjectDaemonInstalls } from "@/hooks/project-queries";
import { groupCheckoutLabel, listOfNames, type ScopeMember } from "@/lib/chatScope";
import { isProjectNotOnChosenMachine, projectCheckoutMissing } from "@/lib/daemon-errors";
import { logger } from "@/lib/logger";
import { setUpPathOn } from "@/lib/projectPlacement";

import { describeCloneError } from "../Projects/cloneTargets";

// A group chat's members being cloned onto its machine: how often the start
// re-reads where they are, and how long it waits for them to land.
const MEMBER_SETUP_POLL_MS = 3_000;
const MEMBER_SETUP_TIMEOUT_MS = 15 * 60_000;

/** Why a chat cannot start on `group` here, or null. */
export function groupStartBlock({
  group,
  members,
  noMachine,
}: {
  /** Undefined until the groups are read: until then, nothing is known to hold it. */
  group: { name: string } | undefined;
  /** Its projects, as they are on the chat's machine. */
  members: ReadonlyArray<ScopeMember>;
  noMachine: boolean;
}): string | null {
  if (members.length > 11) return "A folder chat supports at most 11 projects; choose a smaller folder.";
  if (noMachine) return "A folder chat needs a machine: its projects are checked out side by side on one.";
  const label = groupCheckoutLabel(members);
  return group && label.blocked ? `${group.name}: ${label.text}.` : null;
}

/**
 * Why a start failed on a project not checked out on the chat's machine,
 * once nothing more could be done from here (a group start clones what can
 * be cloned first, and starts again).
 */
export function missingMemberMessage(options: {
  name: string;
  machine: string;
  state: ProjectCheckoutState | undefined;
  installError?: string;
  /** It is a repository, so it can be cloned. */
  canClone: boolean;
  /** Another machine of the user's that has it. */
  switchTo?: string;
  inGroup: boolean;
}): string {
  const { name, machine, state, canClone, switchTo, inGroup } = options;
  if (state === ProjectCheckoutState.CLONING) return `${name} is still being cloned onto ${machine}. Send again once it lands.`;
  if (state === ProjectCheckoutState.CLONE_FAILED) {
    const why = options.installError?.trim();
    return `Cloning ${name} onto ${machine} failed${why ? `: ${why}` : ""}. Send again to try once more.`;
  }
  if (!canClone) {
    const out = inGroup ? ` or take ${name} out of the folder you picked` : "";
    return switchTo
      ? `${name} is a folder on ${switchTo} with no repository to clone, so it can't be put on ${machine}. Start the chat on ${switchTo}${out}.`
      : `${name} is a folder on another machine with no repository to clone, so it can't be put on ${machine}. Connect the machine that holds it${out}.`;
  }
  return `${name} isn't set up on ${machine} yet. Send again once it is.`;
}

export function useGroupChatStart({
  projects,
  installs,
  machineName,
  platformOf,
}: {
  /** The group's projects the person can work in, in group order. */
  projects: ReadonlyArray<Project>;
  installs: Pick<ReturnType<typeof useProjectDaemonInstalls>, "data" | "refetch">;
  machineName: (daemonId: string) => string;
  /** A machine's OS, so a clone lands in a folder that machine can create (setUpPathOn). */
  platformOf: (daemonId: string) => string | undefined;
}) {
  // The members being cloned onto the machine on the way to the start.
  const [settingUpMembers, setSettingUpMembers] = useState<string[] | null>(null);

  // A group chat's members not on its machine are cloned there first, then
  // the start waits for every one to land (AttachProjectToChat's rule: each
  // project must be checked out on the chat's machine). A clone that fails,
  // or that has not landed in MEMBER_SETUP_TIMEOUT_MS, fails the start with
  // the message handed back.
  const setUpGroupMembers = async (daemonId: string, members: ReadonlyArray<ScopeMember>) => {
    const pending = members.filter((m) => m.checkout === "will_clone" || m.checkout === "cloning");
    if (pending.length === 0) return;
    setSettingUpMembers(pending.map((m) => m.name));
    const target = machineName(daemonId);
    for (const member of pending) {
      if (member.checkout !== "will_clone") continue;
      const path = setUpPathOn({
        installs: installs.data ?? [],
        projectId: member.id,
        path: projects.find((p) => p.id === member.id)?.path,
        daemonId,
        platformOf,
      });
      try {
        await createProjectFromRepo({ cloneUrl: member.remote_url ?? "", daemonId, name: member.name, ...(path ? { path } : {}) });
      } catch (err) {
        throw new Error(`Couldn't clone ${member.name} onto ${target}: ${describeCloneError(err, target)}`);
      }
    }
    const deadline = Date.now() + MEMBER_SETUP_TIMEOUT_MS;
    for (;;) {
      const rows = (await installs.refetch()).data ?? [];
      const rowOf = (projectId: string) => rows.find((r) => r.project_id === projectId && r.daemon_id === daemonId);
      const failed = pending.find((m) => rowOf(m.id)?.install_state === ProjectInstallState.FAILED);
      if (failed) {
        const why = rowOf(failed.id)?.install_error?.trim();
        throw new Error(`Couldn't clone ${failed.name} onto ${target}${why ? `: ${why}` : "."}`);
      }
      if (pending.every((m) => rowOf(m.id)?.install_state === ProjectInstallState.INSTALLED)) return;
      if (Date.now() > deadline) {
        throw new Error(`${listOfNames(pending.map((m) => m.name))} ${pending.length === 1 ? "is" : "are"} still being cloned onto ${target}. Send again once ${pending.length === 1 ? "it lands" : "they land"}.`);
      }
      await new Promise((resolve) => setTimeout(resolve, MEMBER_SETUP_POLL_MS));
    }
  };

  // A group start the server refused because a member is not checked out on
  // the chat's machine, when the picker's record said otherwise (stale, or
  // the project missing from it): the member to set up there before the
  // start is sent again. Null when there is nothing to set up: a plain
  // folder (no repository to clone), a refusal about anything else, or a
  // member set up once already in this start (`tried`), so a start never
  // loops. The primary's refusal (daemonchoice: "project is not installed on
  // that daemon") names no project; it is the group's first member, as the
  // server picks it.
  const memberToSetUp = (
    error: unknown,
    daemonId: string,
    tried: ReadonlySet<string>,
  ): { daemonId: string; member: ScopeMember } | null => {
    const missing = projectCheckoutMissing(error);
    const projectId = missing?.projectId ?? (isProjectNotOnChosenMachine(error) ? projects[0]?.id : undefined);
    const project = projectId ? projects.find((p) => p.id === projectId) : undefined;
    if (!project || tried.has(project.id)) return null;
    const target = missing?.daemonId || daemonId;
    if (missing?.state === ProjectCheckoutState.CLONING) return { daemonId: target, member: { ...project, checkout: "cloning" } };
    const remote = project.remote_url || missing?.remoteUrl;
    if (!remote) return null;
    return { daemonId: target, member: { ...project, remote_url: remote, checkout: "will_clone" } };
  };

  // A group start is one step: a member the server found missing from the
  // chat's machine is cloned there, and the start sent again (under the same
  // message id: a refused start made nothing), never bounced.
  const startOnGroup = async <T,>(daemonId: string | undefined, members: ReadonlyArray<ScopeMember>, start: () => Promise<T>): Promise<T> => {
    const setUpDuringStart = new Set<string>();
    try {
      if (daemonId) await setUpGroupMembers(daemonId, members);
      for (;;) {
        try {
          return await start();
        } catch (error) {
          const next = daemonId ? memberToSetUp(error, daemonId, setUpDuringStart) : null;
          if (!next) throw error;
          logger.info("[useGroupChatStart] Group member missing from the chat's machine; setting it up, then starting again", {
            projectId: next.member.id,
            daemonId: next.daemonId,
            checkout: next.member.checkout,
          });
          setUpDuringStart.add(next.member.id);
          await setUpGroupMembers(next.daemonId, [next.member]);
        }
      }
    } finally {
      setSettingUpMembers(null);
    }
  };

  return { settingUpMembers, startOnGroup };
}
