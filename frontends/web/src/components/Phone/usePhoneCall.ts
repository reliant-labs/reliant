// Copyright (c) 2026 Reliant Labs

/**
 * Starting a call from the Phone row or page: in the project of the last one,
 * or in none. Until one was picked, the project the nav shows.
 * Neither needs a machine: a call talks while its chat waits for one, and a
 * call without a project never uses one.
 */

import { useMemo } from "react";
import { create } from "zustand";

import { useProjects } from "../../hooks/project-queries";
import { phoneProjectDefault } from "../../lib/urlState/shellScope";
import { useVoiceLimitStore } from "../../store/voiceLimitStore";
import { useShellCurrentProject } from "../Layout/sidebar/useShellCurrentProject";
import { useOpenCallChat } from "../Voice/callParts";
import { prepareMicrophone } from "../Voice/microphone";
import { callActive, useVoiceCallStore, voiceAvailable } from "../Voice/voiceCallStore";
import "../Voice/voiceCallRuntime";

/** The stored choice of no project. */
const NO_PROJECT = "none";

/** Redraws the row and the page when either changes the choice (phoneProjectDefault holds it). */
const useChoiceVersion = create<{ version: number }>(() => ({ version: 0 }));

/** The project the next call is for (null: none), once the projects are read. */
export function usePhoneProject() {
  const { projects, isLoading, error } = useProjects();
  const current = useShellCurrentProject()?.id;
  useChoiceVersion((s) => s.version);
  const choice = phoneProjectDefault.get();
  const project = useMemo(() => {
    if (choice === NO_PROJECT) return null;
    const byId = (id: string | null | undefined) => projects.find((p) => p.id === id);
    return byId(choice) ?? byId(current) ?? (projects.length === 1 ? projects[0] : null);
  }, [choice, projects, current]);
  return {
    project,
    isLoading,
    /** The projects could not be read, and the person did not choose to call without one. */
    unknown: !!error && projects.length === 0 && choice !== NO_PROJECT,
    choose: (projectId: string | null) => {
      phoneProjectDefault.set(projectId ?? NO_PROJECT);
      useChoiceVersion.setState((s) => ({ version: s.version + 1 }));
    },
  };
}

export function usePhoneCall() {
  const { project, isLoading, unknown } = usePhoneProject();
  const onCall = useVoiceCallStore((s) => callActive(s.phase));
  const hasChat = useVoiceCallStore((s) => s.chatId !== null);
  const start = useVoiceCallStore((s) => s.start);
  const openCallChat = useOpenCallChat();
  const refusal = useVoiceLimitStore((s) => s.reason);
  const ready = onCall ? hasChat : !isLoading && !unknown;
  return {
    /** Whether there is a voice service this person may call. */
    available: voiceAvailable() && (onCall || !refusal),
    /** Why the server says they may not, "" when it does not. */
    refusal,
    onCall,
    ready,
    /** Starts a call, or goes back to the one that is on. */
    call: () => {
      if (!ready) return;
      if (onCall) openCallChat();
      else void start({ projectId: project?.id ?? null, projectName: project?.name ?? null });
    },
    /** The person is about to call. */
    prepare: () => {
      if (!onCall) prepareMicrophone();
    },
  };
}
