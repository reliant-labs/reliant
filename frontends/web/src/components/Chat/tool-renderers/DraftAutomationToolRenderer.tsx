// Copyright (c) 2025 Reliant Labs

/**
 * draft_automation (ui-review report 03, §6.7 option B): the agent drafts an
 * automation — when it runs and what each run does — and the person reviews
 * it. The card shows the draft in words with one action, "Review & create",
 * which opens the automation dialog prefilled. Nothing is created until the
 * person presses Create there; the agent has no tool that turns anything on.
 *
 * Rendered inline in the transcript (ChatMessage), like request_machine: it is
 * a decision for the person, not a record of work.
 */

import { memo, useMemo } from "react";
import { CalendarClock } from "lucide-react";

import { automationDraftFromJson, type AutomationDraft } from "@/hooks/trigger-model";
import { useChat } from "@/hooks/chat-queries";
import { draftToPrefill } from "../../Automations/dialog/draftToPrefill";
import { openAutomationDialog } from "../../Automations/dialog/openAutomationDialog";
import Button from "../../forge-ui/button";
import { toolInputObject } from "../askUserUtils";
import type { ToolContentProps } from "./types";

const text = (value: unknown): string => (typeof value === "string" ? value.trim() : "");

/** An argument a model may have written as a JSON string of itself; the server accepts those too. */
function decoded(value: unknown): unknown {
  if (typeof value !== "string") return value;
  try {
    return JSON.parse(value);
  } catch {
    return undefined;
  }
}

function texts(value: unknown): string[] {
  const list = decoded(value);
  return Array.isArray(list) ? list.map(text).filter(Boolean) : [];
}

/** The `when` argument as the AutomationDraft source it became on the server. */
function draftSource(when: Record<string, unknown>): Record<string, unknown> | undefined {
  switch (text(when.kind)) {
    case "schedule": {
      const interval = text(when.interval);
      return {
        schedule: {
          cron: texts(when.cron).map((c) => c.replace(/\s+/g, " ")),
          timezone: text(when.timezone),
          overlap: "TRIGGER_OVERLAP_POLICY_SKIP",
          ...(interval ? { interval } : {}),
        },
      };
    }
    case "webhook":
      return { webhook: {} };
    case "integration":
      return { integration: { integration: text(when.integration), events: texts(when.events), match: decoded(when.match) ?? {} } };
    case "workflow_event":
      return { workflowEvent: { workflows: texts(when.workflows), outcomes: texts(when.outcomes) } };
    default:
      return undefined;
  }
}

/**
 * The draft a draft_automation call proposed, from its arguments, or
 * undefined. A call the server accepted proposed exactly this: its result,
 * as the chat gets it, is only a sentence for the model.
 */
export function draftFromToolCall(input: unknown): AutomationDraft | undefined {
  const args = toolInputObject(input);
  const when = decoded(args?.when);
  if (!args || !when || typeof when !== "object") return undefined;
  const source = draftSource(when as Record<string, unknown>);
  const summary = text(args.summary);
  const message = text(args.prompt);
  if (!source || !summary || !message) return undefined;
  return automationDraftFromJson({
    summary,
    assumptions: texts(args.assumptions).slice(0, 5),
    definition: {
      name: Array.from(text(args.name).replace(/\s+/g, " ")).slice(0, 80).join(""),
      workflow: text(args.workflow),
      message,
      params: decoded(args.params) ?? {},
      filter: text((when as Record<string, unknown>).filter),
      ...source,
    },
  });
}

/** Reliant's own tool, by its exact name: another MCP server's is mcp__<server>__draft_automation. */
export function isDraftAutomationTool(name: string): boolean {
  return name === "draft_automation";
}

interface DraftAutomationCardProps {
  chatId?: string;
  /** The call's arguments. */
  input: unknown;
}

function DraftAutomationCardComponent({ chatId, input }: DraftAutomationCardProps) {
  const { data: chat } = useChat(chatId);
  const draft = useMemo(() => draftFromToolCall(input), [input]);
  if (!draft) return null;

  const review = () =>
    openAutomationDialog({
      projectId: chat?.projectId,
      workflowRef: draft.workflow || undefined,
      custom: true,
      prefill: draftToPrefill(draft, { projectId: chat?.projectId }),
    });

  return (
    <div data-testid="draft-automation-card" className="my-1.5 w-full rounded-lg border border-border bg-card px-3 py-2.5">
      <div className="flex items-start gap-2.5">
        <CalendarClock className="mt-0.5 h-4 w-4 flex-shrink-0 text-muted-foreground" aria-hidden="true" />
        <div className="min-w-0 flex-1">
          <p className="text-sm font-medium text-foreground">Automation drafted</p>
          <p className="mt-0.5 break-words text-sm text-muted-foreground">{draft.summary}</p>
          <p className="mt-0.5 text-xs text-muted-foreground">Nothing runs until you review it and press Create.</p>
        </div>
        <Button size="sm" onClick={review} data-testid="draft-automation-review">
          Review &amp; create
        </Button>
      </div>
    </div>
  );
}

export const DraftAutomationCard = memo(DraftAutomationCardComponent);

/** The tool-content router's entry, for surfaces that render tool content. */
function DraftAutomationToolRendererComponent({ ctx }: ToolContentProps) {
  if (ctx.viewer || !ctx.result || ctx.result.is_error) return null;
  return <DraftAutomationCard chatId={ctx.chatId} input={ctx.input} />;
}

export const DraftAutomationToolRenderer = memo(DraftAutomationToolRendererComponent);
