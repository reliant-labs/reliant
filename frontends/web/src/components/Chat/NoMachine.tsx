// Copyright (c) 2025 Reliant Labs

/**
 * The surfaces of a chat with no machine (research/NO_MACHINE_CHATS.md §2.4):
 * the header pill, the one-line composer hint, and the "Continue without
 * machine" offer on a chat whose machine is unavailable.
 *
 * The pill and the hint both open ConnectMachineDialog: connecting is the one
 * thing the user can do about having no machine.
 */

import { useState } from "react";
import { CloudOff } from "lucide-react";
import { toast } from "sonner";
import { useChatStore } from "@/store/chatStore";
import { chatNeedsStart } from "@/lib/workflowLifecycle";
import { NO_MACHINE_COMPOSER_HINT, NO_MACHINE_EXPLAINER, NO_MACHINE_PILL } from "@/lib/chatMachine";
import Tooltip from "../forge-ui/tooltip";
import { ConnectMachineDialog } from "./ConnectMachineDialog";
import { StatusBandColumn, useStatusSlotSummary } from "./ComposerStatusSlot";

/** Header pill: "No machine · web & integrations". Opens Connect a machine. */
export function NoMachinePill({ chatId }: { chatId: string }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Tooltip content={`${NO_MACHINE_EXPLAINER}. Click to connect a machine.`} side="bottom" triggerClassName="inline-flex">
        <button
          type="button"
          onClick={() => setOpen(true)}
          data-testid="no-machine-pill"
          aria-label={`${NO_MACHINE_PILL}. Connect a machine`}
          className="inline-flex flex-shrink-0 items-center gap-1 rounded-full border border-border/60 bg-background px-2 py-0.5 text-2xs font-medium text-muted-foreground hover:border-border hover:text-foreground transition-colors"
        >
          <CloudOff className="h-3 w-3" aria-hidden="true" />
          {NO_MACHINE_PILL}
        </button>
      </Tooltip>
      <ConnectMachineDialog chatId={chatId} open={open} onClose={() => setOpen(false)} />
    </>
  );
}

/** The composer's one-line hint, with the way out. */
export function NoMachineComposerHint({ chatId }: { chatId: string }) {
  const [open, setOpen] = useState(false);
  useStatusSlotSummary({ label: NO_MACHINE_PILL, tone: "neutral" });
  return (
    <StatusBandColumn>
      <p
        role="note"
        data-testid="no-machine-composer-hint"
        className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted-foreground"
      >
        <CloudOff className="h-3 w-3 flex-shrink-0" aria-hidden="true" />
        <span>{NO_MACHINE_COMPOSER_HINT}</span>
        <button
          type="button"
          onClick={() => setOpen(true)}
          className="font-medium text-primary-ink hover:underline pointer-coarse:min-h-11"
        >
          Connect a machine
        </button>
      </p>
      <ConnectMachineDialog chatId={chatId} open={open} onClose={() => setOpen(false)} />
    </StatusBandColumn>
  );
}

/**
 * "Continue without machine": branch this chat into one with no machine, at
 * its latest message, and go there. When that leaves a message unanswered the
 * server has the new chat answer it; otherwise the new chat waits for one. If
 * the new chat cannot start, the user stays here and can ask again.
 */
export function ContinueWithoutMachineButton({
  chatId,
  messageId,
  className,
}: {
  chatId: string;
  /** The branch point: the chat's latest message. */
  messageId?: string;
  className?: string;
}) {
  const [busy, setBusy] = useState(false);
  if (!messageId) return null;
  const branch = async () => {
    setBusy(true);
    try {
      const { chat, startError } = await useChatStore.getState().branchChatWithoutMachine(chatId, messageId);
      if (startError) {
        toast.error("The new chat could not start", {
          description: `${startError.replace(/\.+$/, "")}. Your message is still here: choose Continue without machine to try again.`,
          duration: 12_000,
        });
        return;
      }
      toast.success("Continuing without a machine", {
        description: chatNeedsStart(chat)
          ? "A new branch carries the conversation. Send a message to carry on; it can use the web and your integrations."
          : "A new branch has taken up your last message. It can use the web and your integrations.",
      });
    } catch (err) {
      toast.error("Could not continue without a machine", {
        description: err instanceof Error ? err.message : undefined,
      });
    } finally {
      setBusy(false);
    }
  };
  return (
    <button
      type="button"
      onClick={() => void branch()}
      disabled={busy}
      data-testid="continue-without-machine"
      className={className ?? "font-medium text-primary-ink hover:underline disabled:opacity-60"}
    >
      {busy ? "Branching…" : "Continue without machine"}
    </button>
  );
}
