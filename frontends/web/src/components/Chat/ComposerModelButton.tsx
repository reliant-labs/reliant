import { ChevronDown } from "lucide-react";
import { cn } from "@/lib/utils";
import Popover, { type PopoverProps, type PopoverTriggerProps } from "../forge-ui/popover";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_CONTROL } from "./composerControl";
import { ComposerModelName } from "./ComposerModelName";

/** The shared anchor, width and scroll behavior for chat model settings. */
export function ComposerSettingsPopover(props: Omit<PopoverProps, "side" | "label" | "panelClassName">) {
  return <Popover {...props} side="top" label="Chat settings" panelClassName="w-[360px] max-h-[calc(100dvh-16px)] overflow-y-auto overscroll-contain" />;
}

/** The same inline model picker trigger on regular and project conversations. */
export function ComposerModelButton({ triggerProps, name, pinnedId, open, disabled }: {
  triggerProps?: PopoverTriggerProps;
  name?: string;
  pinnedId?: string;
  open?: boolean;
  disabled?: boolean;
}) {
  return (
    <Tooltip content="Model settings" side="top" delay={300} triggerClassName="inline-flex">
      <button
        {...triggerProps}
        type="button"
        aria-label="Model settings"
        className={cn(
          "flex items-center gap-1.5 rounded-full px-2.5 text-xs font-medium transition-colors",
          COMPOSER_CONTROL,
          open ? "bg-primary/20 text-primary-ink" : "bg-[var(--chat-button-bg)] text-[var(--chat-button-text)] hover:bg-[var(--chat-button-hover)]",
        )}
        disabled={disabled}
      >
        <span className="h-1.5 w-1.5 rounded-full bg-muted-foreground" aria-hidden />
        <ComposerModelName name={name} pinnedId={pinnedId} />
        <ChevronDown className="size-3.5 opacity-60" aria-hidden />
      </button>
    </Tooltip>
  );
}
