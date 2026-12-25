/**
 * WorkflowEditorChatPanel - a toggleable floating panel in the workflow editor
 * whose body is the app's ordinary chat UI.
 *
 * No chat is bound to the workflow: the panel's chat id is UI state owned by
 * the caller (the route's `chat` search param). The composer is prefilled with
 * a visible reference to the workflow so the agent knows which one to load,
 * and the empty state suggests things to ask about this workflow.
 *
 * Where the chat runs is NewChatView's rule (lib/chatMachine.ts): the user's
 * machine when they have one, in whatever state, otherwise no machine.
 * Building a workflow needs none — the workflow tools all run on the server —
 * but a machine that is only starting is waited for: no machine is a
 * permanent property of the chat, not a stand-in for "not up yet".
 *
 * When the workflow has gained `triggers:` (the agent declared them) and none
 * is on yet, the panel offers "Turn on" right where the conversation is: the
 * agent can declare a trigger but never turn one on, so this is the person's
 * one-click next step (report 03, P11).
 */

import { useEffect, useState } from "react";
import { CalendarClock, Maximize2, Plus, X } from "lucide-react";
import Button from "../forge-ui/button";
import { ReliantIcon } from "../icons/ReliantIcon";
import { cn } from "../../lib/utils";
import { NewChatView } from "../Chat/NewChatView";
import type { ComposerPrefill } from "../Chat/ChatInput";
import { ChatContainer } from "../Chat/ChatContainer";
import { MARKED_SELECTOR, useGuideClearance } from "../Onboarding/guideClearance";
import { BuilderChatEmptyState } from "./BuilderChatEmptyState";
import { useRunRoute } from "../runs/RunRouteLoader";
import { LoadingSpinner } from "../Layout/LoadingSpinner";
import { useProjectStore } from "../../store/projectStore";
import { useWorkspaceStateStore } from "../../store/workspaceStateStore";

export type PanelSize = "normal" | "maximized";

/** The panel's and its button's distance from the window's edges. */
const EDGE_PX = 24;

const WORKFLOW_REFERENCE_PATTERN = /^Workflow `[^`]*`: $/;

export function workflowReferencePrefill(workflowSlug: string): string {
  return `Workflow \`${workflowSlug}\`: `;
}

interface WorkflowEditorChatPanelProps {
  /** Slug the agent should use to address the workflow being edited. */
  workflowSlug?: string;
  /** Current chat shown in the panel (route search param); none shows a new-chat composer. */
  chatId?: string;
  onChatIdChange: (chatId: string | undefined) => void;
  /** A builder test run owns the chat stream slot; the panel's chat stays unmounted so it cannot take it back. */
  isStreamYielded?: boolean;
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  panelSize: PanelSize;
  onPanelSizeChange: (size: PanelSize) => void;
  /** Whether a config panel is open (shifts the closed-state button left). */
  isConfigPanelOpen?: boolean;
  /** The workflow declares triggers that are not on yet: offer to turn them on. */
  turnOn?: { summary: string; onTurnOn: () => void };
}

export function WorkflowEditorChatPanel({
  workflowSlug,
  chatId,
  onChatIdChange,
  isStreamYielded = false,
  isOpen,
  onOpenChange,
  panelSize,
  onPanelSizeChange,
  isConfigPanelOpen = false,
  turnOn,
}: WorkflowEditorChatPanelProps) {
  // Above a call's card, never the composer: that is the panel's own.
  const bottom = useGuideClearance(true, { edge: EDGE_PX, width: Infinity, clear: MARKED_SELECTOR });
  if (!isOpen) {
    return (
      <button
        onClick={() => {
          onOpenChange(true);
          onPanelSizeChange("normal");
        }}
        className={cn(
          "fixed z-50",
          isConfigPanelOpen ? "right-[440px] px-4 py-3" : "right-6 px-6 py-4 gap-3",
          "flex items-center gap-2",
          // A raised neutral pill carrying the two-color mark: the mark is
          // the brand moment, so the fill stays out of its way (it was a
          // blue-to-purple gradient that grew on hover).
          "bg-popover border border-border text-foreground rounded-full shadow-lg",
          "hover:bg-muted transition-colors",
        )}
        style={{ bottom }}
        title="Chat"
      >
        <ReliantIcon className="w-5 h-5" />
        <span className="font-medium text-sm">{isConfigPanelOpen ? "Chat" : "Chat with an agent"}</span>
      </button>
    );
  }

  return (
    <div
      className={cn(
        "fixed right-6 z-50 flex flex-col",
        "bg-background border border-border rounded-xl shadow-2xl overflow-hidden",
        "transition-all duration-200",
        panelSize === "maximized" ? "w-[600px]" : "w-[400px]",
      )}
      // Lifted, it is that much shorter: its top stays clear of the config panel.
      style={{ bottom, height: `calc(${panelSize === "maximized" ? "80vh" : "500px"} - ${bottom - EDGE_PX}px)` }}
    >
      <div className="flex items-center justify-between px-3 py-2 border-b border-border bg-muted/30">
        <div className="flex items-center gap-2">
          <ReliantIcon className="w-4 h-4 text-primary-ink" />
          <span className="font-medium text-sm">Chat</span>
        </div>
        <div className="flex items-center gap-2">
          {chatId && (
            <button
              onClick={() => onChatIdChange(undefined)}
              className="p-1.5 hover:bg-muted rounded-md transition-colors text-muted-foreground hover:text-foreground"
              title="New chat"
            >
              <Plus className="w-4 h-4" />
            </button>
          )}
          <button
            onClick={() => onPanelSizeChange(panelSize === "normal" ? "maximized" : "normal")}
            className="p-1.5 hover:bg-muted rounded-md transition-colors"
            title={panelSize === "maximized" ? "Restore" : "Maximize"}
          >
            <Maximize2 className="w-4 h-4" />
          </button>
          <button
            onClick={() => onOpenChange(false)}
            className="p-1.5 hover:bg-muted rounded-md transition-colors"
            title="Close"
          >
            <X className="w-4 h-4" />
          </button>
        </div>
      </div>

      {turnOn && (
        <div className="flex items-center gap-2.5 border-b border-border bg-card px-3 py-2" data-testid="builder-turn-on-card">
          <CalendarClock className="h-4 w-4 flex-shrink-0 text-muted-foreground" aria-hidden="true" />
          <p className="min-w-0 flex-1 text-xs text-muted-foreground">
            <span className="font-medium text-foreground">Not on yet.</span> {turnOn.summary}
          </p>
          <Button size="sm" onClick={turnOn.onTurnOn}>
            Turn on
          </Button>
        </div>
      )}

      <div className="flex-1 min-h-0">
        {isStreamYielded ? (
          <div role="status" className="p-4 text-sm text-muted-foreground">
            Chat paused while the test run streams to the canvas.
          </div>
        ) : chatId ? (
          <ExistingChat key={chatId} chatId={chatId} />
        ) : (
          <NewChatWithWorkflowReference workflowSlug={workflowSlug} onChatCreated={onChatIdChange} />
        )}
      </div>
    </div>
  );
}

function ExistingChat({ chatId }: { chatId: string }) {
  const route = useRunRoute(chatId);
  if (route.status === "loading") {
    return <LoadingSpinner />;
  }
  if (route.status === "ready") {
    return <ChatContainer tabId={chatId} />;
  }
  return (
    <div role="alert" className="p-4 text-sm text-muted-foreground">
      {route.status === "not_found" ? "This chat could not be found." : route.message}
    </div>
  );
}

function NewChatWithWorkflowReference({
  workflowSlug,
  onChatCreated,
}: {
  workflowSlug?: string;
  onChatCreated: (chatId: string) => void;
}) {
  const projectId = useProjectStore((state) => state.currentProject?.id);
  if (!workflowSlug || !projectId) return <LoadingSpinner />;
  // Keyed by the reference: a new workflow gets a fresh composer and a fresh
  // reference.
  const reference = workflowReferencePrefill(workflowSlug);
  return (
    <WorkflowNewChat
      key={reference}
      projectId={projectId}
      workflowSlug={workflowSlug}
      reference={reference}
      onChatCreated={onChatCreated}
    />
  );
}

function WorkflowNewChat({
  projectId,
  workflowSlug,
  reference,
  onChatCreated,
}: {
  projectId: string;
  workflowSlug: string;
  reference: string;
  onChatCreated: (chatId: string) => void;
}) {
  // The reference is handed to the composer directly. It used to go through
  // the new-chat draft, which the composer reads when it mounts; but when the
  // slug changed (New workflow lands on /workflow/new, then on the draft's
  // slug) the composer re-mounted and read the draft before the new reference
  // was written, so it opened empty. A draft the user typed is theirs; only an
  // empty draft or a stale reference to another workflow is replaced.
  const [composerPrefill, setComposerPrefill] = useState<ComposerPrefill | undefined>(() => {
    const existing = useWorkspaceStateStore.getState().getNewChatDraft(projectId);
    return existing === "" || WORKFLOW_REFERENCE_PATTERN.test(existing) ? { text: reference, id: 0 } : undefined;
  });

  // The composer saves what it shows as the project's new-chat draft. A bare
  // reference to this workflow means nothing on the app's own new-chat screen.
  useEffect(
    () => () => {
      const drafts = useWorkspaceStateStore.getState();
      if (drafts.getNewChatDraft(projectId) === reference) drafts.clearNewChatDraft(projectId);
    },
    [projectId, reference],
  );

  const pickSuggestion = (text: string) =>
    setComposerPrefill((previous) => ({ text: reference + text, id: (previous?.id ?? 0) + 1 }));

  return (
    <NewChatView
      tabId="workflow-editor"
      onChatCreated={onChatCreated}
      composerPrefill={composerPrefill}
      emptyState={({ noMachine }) => (
        <BuilderChatEmptyState workflowSlug={workflowSlug} noMachine={noMachine} onPick={pickSuggestion} />
      )}
    />
  );
}
