// Copyright (c) 2026 Reliant Labs

/**
 * A library entry's or a strategy's suggested workflow
 * (suggested_workflow_md): the description, "Create this workflow", and a
 * link to the guide on automating GTM work.
 *
 * "Create this workflow" opens a regular chat with a prompt waiting, unsent
 * (AskAgentButton, workflowDraftPrompt): the agent loads the workflow-builder
 * skill and builds the workflow with create_workflow as the person's own user
 * workflow, left a draft and never enabled. A user workflow needs no
 * repository or machine sync, so no workspace is made for it: the prompt goes
 * straight to the project's new chat. Nothing is created until the person
 * sends.
 */

import { ExternalLink } from "lucide-react";
import { WorkflowsIcon } from "@/components/icons/WorkflowsIcon";

import { AskAgentButton } from "./AskAgentButton";
import { workflowDraftPrompt } from "./askAgent";
import { OutboundLink } from "./ui";

/** forge's generic guide to automating GTM work. */
export const AUTOMATE_GUIDE_URL = "https://github.com/reliant-labs/forge/blob/main/internal/templates/project/skills/general/gtm/automate/SKILL.md";

export const WORKFLOW_CHAT_OPENED = "Chat opened: send the prompt to draft your workflow";

export function SuggestedWorkflow({ text, title = "Suggested workflow" }: { text: string; title?: string }) {
  if (!text.trim()) return null;
  return (
    <section aria-label={title} className="space-y-2" data-testid="gtm-suggested-workflow">
      <h3 className="text-sm font-medium text-ink">{title}</h3>
      <div data-testid="gtm-suggested-workflow-text" className="whitespace-pre-wrap rounded-lg border border-border bg-surface-sunken p-3 text-sm text-ink">
        {text}
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <AskAgentButton slug="workflow" label="Create this workflow" icon={<WorkflowsIcon />} variant="outline" prompt={workflowDraftPrompt(text)} startedToast={WORKFLOW_CHAT_OPENED} preferWorkspace={false} />
        <OutboundLink url={AUTOMATE_GUIDE_URL} className="inline-flex items-center gap-1 text-xs text-ink-muted underline underline-offset-2 hover:text-ink">
          How to automate this
          <ExternalLink className="size-3" aria-hidden="true" />
        </OutboundLink>
      </div>
      <p className="text-xs text-ink-muted">The agent builds it as your own workflow and leaves it a draft. Nothing runs until you turn it on.</p>
    </section>
  );
}
