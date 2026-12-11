// Copyright (c) 2025 Reliant Labs

/**
 * The way into the app-building chat from a page outside the chat shell (appStart.ts).
 *
 * The app-building composer is a new chat in a project, and a chat needs a
 * machine, so this always lands somewhere that moves the person forward:
 *
 *   chats cannot run yet    where Set up chats goes (chatSetupPath): the
 *                           wizard, or Settings › Machines
 *   a project to build in   its chats, with the starter in the composer
 *   no project yet          the default project onboarding's Build an app
 *                           starts in (ensureDefaultProject), then its chats;
 *                           if that fails, or the machine list has not
 *                           answered, the Add project dialog
 *
 * The last case used to navigate to the chat home with `?start=app`, which
 * with no project renders the shell's first-run state (NoProjectsState): a
 * second "Projects / No projects yet" page that looks like the one the
 * person clicked from, so the link read as doing nothing.
 */

import { useCallback } from "react";
import { useNavigate } from "@tanstack/react-router";

import { isCloudDaemon } from "@/components/Projects/picker/format";
import { getCachedProjects } from "@/hooks/project-queries";
import { useDaemonStatus } from "@/hooks/useDaemonStatus";
import { logger } from "@/lib/logger";
import { projectChatsPath } from "@/lib/paths";
import { toast } from "@/lib/toast-manager";
import { openAddProject } from "@/store/addProjectDialogStore";
import { useChatStore } from "@/store/chatStore";
import { useProjectStore } from "@/store/projectStore";
import { useWorktreeStore } from "@/store/worktreeStore";

import { chatSetupNeeded, chatSetupPath } from "../OnboardingFlow/onboardingGatePolicy";
import { useChatSetup } from "../OnboardingFlow/useChatSetup";
import { ensureDefaultProject } from "../OnboardingFlow/useOnboardingComplete";
import { START_APP } from "./appStart";

/** Open a new chat in the current project (or the first one, or a new default one) with the app-building composer. */
export function useStartBuildingApp(): () => void {
  const navigate = useNavigate();
  const setup = useChatSetup();
  const { activeDaemon } = useDaemonStatus();
  const cloud = isCloudDaemon(activeDaemon?.daemonType);
  return useCallback(() => {
    if (chatSetupNeeded(setup)) {
      void navigate({ href: chatSetupPath(setup) });
      return;
    }
    const open = (projectId: string) => {
      // A new chat, not whichever chat the project last had open.
      useChatStore.getState().clearCurrentChat(useWorktreeStore.getState().currentWorktreeId);
      void navigate({ to: projectChatsPath(projectId), search: { start: START_APP } });
    };
    const project = useProjectStore.getState().currentProject ?? getCachedProjects()[0] ?? null;
    if (project) {
      open(project.id);
      return;
    }
    // Only make a project on a machine known to be there; while that is still
    // being read (or could not be), Add project offers the choices instead.
    if (setup !== "ready") {
      openAddProject();
      return;
    }
    void ensureDefaultProject({ cloud }).then(open, (err: unknown) => {
      logger.warn("[startBuilding] could not create a project to build in", err);
      toast.error("Couldn't create a project to build in. Add one to start building.");
      openAddProject();
    });
  }, [navigate, setup, cloud]);
}
