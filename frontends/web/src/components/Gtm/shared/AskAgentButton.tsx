// Copyright (c) 2026 Reliant Labs

/**
 * A GTM page's "Ask the agent" button: one click opens a regular chat with
 * the page's prompt waiting in the composer, unsent; the person reads, edits
 * and sends it. No panel on the page, no workflow. Where the chat starts is
 * gtmChatRoute (askAgent.ts): a fresh workspace on a machine that is online
 * and has the project, else the project's new-chat view (No machine for
 * someone with none).
 *
 * Nothing ends at an error toast: a workspace that cannot be made falls back
 * to the new-chat view, and a new chat that cannot open falls back to the
 * prompt to copy. The copy dialog is also what the forge shell or a demo
 * gets; a projects read that failed says so rather than claiming there are
 * none. When the clipboard refuses, the prompt is selected in its box for a
 * manual copy.
 *
 * Someone with no project gets one: their GTM project with no checkout
 * (gtmProject.ts), made on that first click, so the ask needs no repository
 * or machine. Only if it cannot be made is the prompt offered to copy (with
 * Add a project).
 */

import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { Sparkles } from "lucide-react";
import { useRef, useState, type ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import { daemonRegistryServiceQueries } from "@/hooks/daemon-registry-service-hooks_gen";
import { fetchProjects } from "@/hooks/project-queries";
import { projectServiceQueries } from "@/hooks/project-service-hooks_gen";
import { logger } from "@/lib/logger";
import { projectChatsPath } from "@/lib/paths";
import { toast } from "@/lib/toast-manager";
import { openAddProject } from "@/store/addProjectDialogStore";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";
import { mostRecentProject, useProjectStore, type Project } from "@/store/projectStore";

import { useAskAgentMode } from "../../Forge/Observability/AskReliant/askAgentMode";
import { startAskReliantChat } from "../../Forge/Observability/AskReliant/startAskReliantChat";
import { askWorkspaceName, gtmChatRoute, type GtmChatRoute, type GtmChatRouteInput } from "./askAgent";
import { createGtmProject, GTM_PROJECT_CREATED, pickAskProject } from "./gtmProject";

export const PROMPT_COPIED = "Prompt copied, paste it into a new chat";
export const PROMPT_COPY_FAILED = "Couldn't copy the prompt. It is selected below: copy it, then paste it into a new chat.";

/** Why the prompt is offered to copy rather than in a chat. */
export type CopyReason = "handoff" | "no_project" | "projects_unreadable" | "start_failed";

/** A read, or undefined when it fails: an unread list is not an empty one. */
async function readOrUndefined<T>(read: () => Promise<T>): Promise<T | undefined> {
  try {
    return await read();
  } catch {
    return undefined;
  }
}

/** fetchQuery answers from the shared cache while it is this fresh (the readers' own staleTime), else reads once. */
const FRESH_MS = 30_000;

function readDaemons(queryClient: QueryClient): Promise<GtmChatRouteInput["daemons"]> {
  return readOrUndefined(async () => (await queryClient.fetchQuery({ ...daemonRegistryServiceQueries.listDaemons({}), staleTime: FRESH_MS })).daemons);
}

async function readMachines(queryClient: QueryClient): Promise<Pick<GtmChatRouteInput, "daemons" | "installs">> {
  const [daemons, installs] = await Promise.all([readDaemons(queryClient), readInstalls(queryClient)]);
  return { daemons, installs };
}

function readInstalls(queryClient: QueryClient): Promise<GtmChatRouteInput["installs"]> {
  return readOrUndefined(async () => (await queryClient.fetchQuery({ ...projectServiceQueries.listProjectDaemons({}), staleTime: FRESH_MS })).projectDaemons);
}

/** A prompt, or one built for where the chat starts. */
export type AskPrompt = string | ((route: GtmChatRoute) => string);

export interface AskAgentOptions {
  /** Names the workspace (`ask-gtm-<slug>-…`) and the copy dialog's input. */
  slug: string;
  /** The copy dialog's title. */
  title: string;
  /** Said once the chat opens with the prompt waiting (a workspace or the new chat). */
  startedToast?: string;
  /**
   * False: the work needs no checkout (a user workflow), so no workspace is
   * made: the prompt goes to the project's new chat on every route.
   */
  preferWorkspace?: boolean;
}

/**
 * The ask itself, for a caller that is not one button (a menu of prompts):
 * `ask(prompt)` opens the chat, `starting` while it does, and `dialog` is the
 * copy dialog to render when no chat could start.
 */
export function useAskAgent({ slug, title, startedToast, preferWorkspace = true }: AskAgentOptions) {
  const queryClient = useQueryClient();
  const router = useRouter({ warn: false });
  const { mode } = useAskAgentMode();
  const [starting, setStarting] = useState(false);
  const [copying, setCopying] = useState<{ reason: CopyReason; prompt: string } | null>(null);

  /** The project's new chat with the prompt in its composer; false when it could not open. */
  async function openInNewChat(project: Project, prompt: string): Promise<boolean> {
    const handoff = useComposerHandoffStore.getState();
    handoff.offer({ projectId: project.id, worktreeId: "", text: prompt });
    const offerId = useComposerHandoffStore.getState().pending?.id;
    try {
      await openNewChat({ projectId: project.id });
      return true;
    } catch (error) {
      logger.warn("[GTM] could not open a new chat for an ask", { projectId: project.id, error });
      // Withdraw this click's offer, and only it: no later new chat should pick
      // up a prompt the person never saw land, and an offer made since is not ours.
      useComposerHandoffStore.setState((state) => (state.pending?.id === offerId ? { pending: null } : state));
      return false;
    }
  }

  async function ask(promptFor: AskPrompt) {
    const build = (route: GtmChatRoute) => (typeof promptFor === "string" ? promptFor : promptFor(route));
    const offerCopy = (reason: CopyReason) => setCopying({ reason, prompt: build("copy") });
    if (mode === "handoff") {
      offerCopy("handoff");
      return;
    }
    setStarting(true);
    try {
      let project = useProjectStore.getState().currentProject ?? undefined;
      if (!project) {
        let projects: Project[];
        try {
          projects = await fetchProjects();
        } catch (error) {
          logger.warn("[GTM] could not read projects for an ask", { error });
          offerCopy("projects_unreadable");
          return;
        }
        project = pickAskProject(undefined, projects, mostRecentProject);
      }
      if (!project) {
        // None yet: their GTM project, which needs no repository or machine.
        try {
          project = await createGtmProject();
          toast.success(GTM_PROJECT_CREATED);
        } catch (error) {
          logger.warn("[GTM] could not create the GTM project for an ask", { error });
          offerCopy("no_project");
          return;
        }
      }
      // A project with no checkout is on no machine: nothing to read.
      // No checkout wanted: no machine reads either, the new chat picks its own.
      const route = project.no_checkout
        ? "no_machine"
        : preferWorkspace
          ? gtmChatRoute({ handoff: false, projectId: project.id, ...(await readMachines(queryClient)) })
          : "new_chat";
      if (route === "workspace") {
        let worktreeId: string | undefined;
        try {
          await startAskReliantChat({
            project,
            prompt: build("workspace"),
            workspaceName: askWorkspaceName(slug),
            send: false,
            openProject: (projectId) => void router?.navigate({ to: projectChatsPath(projectId), search: {} }),
            onWorktreeCreated: (id) => {
              worktreeId = id;
            },
          });
          if (startedToast) toast.info(startedToast);
          return;
        } catch (error) {
          // The new-chat view can still start it, on whichever machine it picks.
          // A workspace made before the failure is left in place, not deleted:
          // deleteWorktree archives with its own toasts and a chat reload, and
          // may wake the machine, which is no fallback. Its id is logged so it
          // can be found (it is named ask-gtm-<slug>-…).
          logger.warn("[GTM] could not start an ask on a workspace; opening a new chat instead", { projectId: project.id, worktreeId, error });
        }
      }
      const opened = await openInNewChat(project, build(route === "workspace" ? "new_chat" : route));
      if (!opened) offerCopy("start_failed");
      else if (startedToast) toast.info(startedToast);
    } finally {
      setStarting(false);
    }
  }

  const dialog = copying && <CopyPromptDialog slug={slug} title={title} reason={copying.reason} initialPrompt={copying.prompt} onClose={() => setCopying(null)} />;
  return { ask, starting, dialog };
}

export interface AskAgentButtonProps extends Omit<AskAgentOptions, "title"> {
  label?: string;
  /** The prompt, or one built for where the chat starts. */
  prompt: AskPrompt;
  icon?: ReactNode;
  variant?: "primary" | "secondary" | "outline";
  size?: "xs" | "sm";
}

export function AskAgentButton({ label = "Ask the agent", prompt, icon = <Sparkles />, variant = "secondary", size = "sm", ...options }: AskAgentButtonProps) {
  const { ask, starting, dialog } = useAskAgent({ ...options, title: label });
  return (
    <>
      <Button variant={variant} size={size} leftIcon={icon} onClick={() => void ask(prompt)} loading={starting}>
        {label}
      </Button>
      {dialog}
    </>
  );
}

const COPY_DESCRIPTION: Record<CopyReason, string> = {
  handoff: "Paste this prompt into your agent.",
  no_project: "A chat here starts in one of your projects, and yours could not be made just now. Copy this prompt into a chat of your own, or add a project first.",
  projects_unreadable: "Copy this prompt into a chat of your own, or close this and try again.",
  start_failed: "Copy this prompt into a new chat, or close this and try again.",
};

/** Said as an error, above the prompt, when something failed rather than was missing. */
const COPY_ERROR: Partial<Record<CopyReason, string>> = {
  projects_unreadable: "Couldn't read your projects, so no chat was started.",
  start_failed: "Couldn't open the chat.",
};

function CopyPromptDialog({ slug, title, reason, initialPrompt, onClose }: { slug: string; title: string; reason: CopyReason; initialPrompt: string; onClose: () => void }) {
  const [prompt, setPrompt] = useState(initialPrompt);
  const promptRef = useRef<HTMLTextAreaElement>(null);
  const id = `gtm-ask-prompt-${slug}`;
  const error = COPY_ERROR[reason];

  async function copy() {
    try {
      await navigator.clipboard.writeText(prompt);
      toast.success(PROMPT_COPIED);
    } catch {
      // Leave it to a person: the prompt, selected, ready to copy by hand.
      promptRef.current?.focus();
      promptRef.current?.select();
      toast.warning(PROMPT_COPY_FAILED);
    }
  }

  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      sheetOnMobile
      title={title}
      description={COPY_DESCRIPTION[reason]}
      footer={
        <div className="flex w-full flex-wrap justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose}>
            Cancel
          </Button>
          {reason === "no_project" && (
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                onClose();
                openAddProject();
              }}
            >
              Add a project
            </Button>
          )}
          <Button variant="primary" size="sm" onClick={() => void copy()}>
            Copy prompt
          </Button>
        </div>
      }
    >
      {error && (
        <p role="alert" className="mb-3 text-sm text-danger-ink">
          {error}
        </p>
      )}
      <label className="mb-1.5 block text-sm font-medium text-ink" htmlFor={id}>
        Prompt
      </label>
      <Textarea ref={promptRef} id={id} value={prompt} onChange={(e) => setPrompt(e.target.value)} rows={8} resize="vertical" />
    </Modal>
  );
}
