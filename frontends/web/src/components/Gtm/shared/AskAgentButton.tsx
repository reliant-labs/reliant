// Copyright (c) 2026 Reliant Labs

/**
 * A GTM page's "Ask the agent" button: one click opens a regular chat with
 * the page's prompt waiting in the composer, unsent; the person reads, edits
 * and sends it. No panel on the page, no workflow. Where the chat starts is
 * gtmChatRoute (askAgent.ts): a fresh workspace on the person's machine, else
 * the project's new-chat view (No machine for someone with none).
 *
 * Where no chat can start (the forge shell or a demo, or no project yet), the
 * button opens the prompt to copy instead; when the clipboard refuses, the
 * prompt is selected in its box for a manual copy.
 */

import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { Sparkles } from "lucide-react";
import { useRef, useState, type ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import type { DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";
import { cachedDaemonList } from "@/hooks/daemon-registry-queries";
import { daemonRegistryServiceQueries } from "@/hooks/daemon-registry-service-hooks_gen";
import { fetchProjects } from "@/hooks/project-queries";
import { projectChatsPath } from "@/lib/paths";
import { toast } from "@/lib/toast-manager";
import { openAddProject } from "@/store/addProjectDialogStore";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";
import { mostRecentProject, useProjectStore } from "@/store/projectStore";

import { useAskAgentMode } from "../../Forge/Observability/AskReliant/askAgentMode";
import { startAskReliantChat } from "../../Forge/Observability/AskReliant/startAskReliantChat";
import { askWorkspaceName, gtmChatRoute, type GtmChatRoute } from "./askAgent";

export const PROMPT_COPIED = "Prompt copied, paste it into a new chat";
export const PROMPT_COPY_FAILED = "Couldn't copy the prompt. It is selected below: copy it, then paste it into a new chat.";

/** The person's machines, from the cache when it has them; undefined when they cannot be read. */
async function readDaemons(queryClient: QueryClient): Promise<DaemonInfo[] | undefined> {
  const cached = cachedDaemonList(queryClient);
  if (cached) return cached;
  try {
    return (await queryClient.fetchQuery(daemonRegistryServiceQueries.listDaemons({}))).daemons;
  } catch {
    return undefined;
  }
}

export interface AskAgentButtonProps {
  label?: string;
  /** Names the workspace (`ask-gtm-<slug>-…`) and the copy dialog's input. */
  slug: string;
  /** The prompt, or one built for where the chat starts. */
  prompt: string | ((route: GtmChatRoute) => string);
  icon?: ReactNode;
  variant?: "primary" | "secondary";
}

export function AskAgentButton({ label = "Ask the agent", slug, prompt: promptFor, icon = <Sparkles />, variant = "secondary" }: AskAgentButtonProps) {
  const queryClient = useQueryClient();
  const router = useRouter({ warn: false });
  const { mode } = useAskAgentMode();
  const [starting, setStarting] = useState(false);
  // The copy dialog: why no chat started, and the prompt.
  const [copying, setCopying] = useState<{ noProject: boolean; prompt: string } | null>(null);
  const build = (route: GtmChatRoute) => (typeof promptFor === "string" ? promptFor : promptFor(route));

  async function ask() {
    if (mode === "handoff") {
      setCopying({ noProject: false, prompt: build("copy") });
      return;
    }
    setStarting(true);
    try {
      const project = useProjectStore.getState().currentProject ?? mostRecentProject(await fetchProjects().catch(() => []));
      const route = gtmChatRoute({ handoff: false, hasProject: !!project, daemons: project ? await readDaemons(queryClient) : [] });
      const prompt = build(route);
      if (!project || route === "copy") {
        setCopying({ noProject: true, prompt });
      } else if (route === "workspace") {
        await startAskReliantChat({
          project,
          prompt,
          workspaceName: askWorkspaceName(slug),
          send: false,
          openProject: (projectId) => void router?.navigate({ to: projectChatsPath(projectId), search: {} }),
        });
      } else {
        // No workspace to make without a machine: the project's new chat, which
        // takes the prompt from the handoff (MainNewChatView) and picks the machine.
        useComposerHandoffStore.getState().offer({ projectId: project.id, worktreeId: "", text: prompt });
        await openNewChat({ projectId: project.id });
      }
    } catch (error) {
      void toast.error(error);
    } finally {
      setStarting(false);
    }
  }

  return (
    <>
      <Button variant={variant} size="sm" leftIcon={icon} onClick={() => void ask()} loading={starting}>
        {label}
      </Button>
      {copying && <CopyPromptDialog slug={slug} title={label} noProject={copying.noProject} initialPrompt={copying.prompt} onClose={() => setCopying(null)} />}
    </>
  );
}

function CopyPromptDialog({ slug, title, noProject, initialPrompt, onClose }: { slug: string; title: string; noProject: boolean; initialPrompt: string; onClose: () => void }) {
  const [prompt, setPrompt] = useState(initialPrompt);
  const promptRef = useRef<HTMLTextAreaElement>(null);
  const id = `gtm-ask-prompt-${slug}`;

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
      description={
        noProject
          ? "A chat here starts in one of your projects, and you have none yet. Copy this prompt into a chat of your own, or add a project first."
          : "Paste this prompt into your agent."
      }
      footer={
        <div className="flex w-full flex-wrap justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose}>
            Cancel
          </Button>
          {noProject && (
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
      <label className="mb-1.5 block text-sm font-medium text-ink" htmlFor={id}>
        Prompt
      </label>
      <Textarea ref={promptRef} id={id} value={prompt} onChange={(e) => setPrompt(e.target.value)} rows={8} resize="vertical" />
    </Modal>
  );
}
