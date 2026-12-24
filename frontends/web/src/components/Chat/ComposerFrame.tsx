import type { HTMLAttributes, ReactNode, Ref } from "react";
import { Plus } from "lucide-react";
import { cn } from "@/lib/utils";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_ROUND_BUTTON } from "./composerControl";
import "./chat-composer.css";

interface ComposerFrameProps {
  children: ReactNode;
  containerRef?: Ref<HTMLDivElement>;
  streaming?: boolean;
  pendingQuestion?: boolean;
  dragging?: boolean;
  onClick?: HTMLAttributes<HTMLDivElement>["onClick"];
  dragHandlers?: Pick<HTMLAttributes<HTMLDivElement>, "onDragEnter" | "onDragOver" | "onDragLeave" | "onDrop">;
  overlay?: ReactNode;
  options?: ReactNode;
}

/** One conversation-width surface for every composer, regardless of placement. */
export function ComposerFrame({ children, containerRef, streaming, pendingQuestion, dragging, onClick, dragHandlers, overlay, options }: ComposerFrameProps) {
  return (
    <div className={cn("layout-stable relative z-20 min-h-0", streaming && "chat-streaming")}>
      <div className="px-[var(--chat-gutter)]">
        <div className="mx-auto max-w-[var(--chat-column)]">
          <div ref={containerRef} className="composer-root mb-[4px] mt-[3px]">
            <div
              className={cn(
                "chat-input-container relative cursor-text rounded-2xl border bg-background p-2 transition-[border-color,box-shadow] duration-200",
                pendingQuestion ? "border-warning/70" : "border-border focus-within:border-ring focus-within:ring-1 focus-within:ring-ring",
                dragging && "bg-[var(--chat-drag-bg,var(--transparent-button-hover))]",
              )}
              data-onboarding="chat-input"
              data-composer
              onClick={onClick}
              {...dragHandlers}
            >
              {overlay}
              <div className="relative z-[1001] flex flex-col gap-1">{children}</div>
            </div>
          </div>
        </div>
      </div>
      {options}
    </div>
  );
}

interface ComposerGridProps {
  chips?: ReactNode;
  onOpenOptions: () => void;
  showRequiredDot?: boolean;
  editor: ReactNode;
  tools?: ReactNode;
  toolsRef?: Ref<HTMLDivElement>;
  action: ReactNode;
}

/** Same ⊕ trigger and slot positions, with capabilities supplied by the caller. */
export function ComposerGrid({ chips, onOpenOptions, showRequiredDot, editor, tools, toolsRef, action }: ComposerGridProps) {
  return (
    <div className="composer-grid">
      {chips && (
        <div className="composer-chips mb-1 flex min-w-0 flex-col gap-1 px-1 pt-1">
          <div className="flex gap-1.5 overflow-x-auto" data-testid="composer-chips">{chips}</div>
        </div>
      )}
      <div className="composer-plus" data-onboarding="chat-controls">
        <Tooltip content="Chat options" side="top" delay={300} triggerClassName="inline-flex">
          <button type="button" aria-label="Chat options" aria-haspopup="dialog" onClick={onOpenOptions} className={cn(COMPOSER_ROUND_BUTTON, "text-muted-foreground hover:bg-foreground/5 hover:text-foreground")}>
            <Plus className="h-5 w-5" aria-hidden />
            {showRequiredDot && <span data-testid="options-required-dot" className="absolute right-1 top-1 h-2 w-2 rounded-full bg-destructive" aria-hidden />}
          </button>
        </Tooltip>
      </div>
      <div className="composer-text">{editor}</div>
      <div ref={toolsRef} className="composer-tools" data-testid="composer-tools">{tools}</div>
      <div className="composer-action">{action}</div>
    </div>
  );
}
