// Copyright (c) 2026 Reliant Labs

/**
 * "Cancel", for work that waits for the chat's machine: a run held for it
 * (ChatActivity.WAITING_FOR_DAEMON), or a message queued for it whose run has
 * ended (QUEUED_FOR_MACHINE). It ends the run, so nothing starts when the
 * machine connects.
 *
 * Not the chat's Stop: that one pauses, and there is no step here to pause.
 */

import { toast } from "sonner";
import { runErrorMessage, useRunControl } from "@/hooks/run-queries";

export function CancelMachineWaitButton({ chatId }: { chatId: string }) {
  const control = useRunControl();
  return (
    <button
      type="button"
      onClick={() =>
        control.mutate(
          { chatId, action: "stop" },
          { onError: (error) => toast.error("Could not cancel", { description: runErrorMessage(error) }) },
        )
      }
      disabled={control.isPending}
      title="Don't go on when the machine connects"
      className="text-xs font-medium text-muted-foreground hover:text-foreground hover:underline disabled:opacity-60 disabled:no-underline touch:min-h-[44px]"
    >
      {control.isPending ? "Cancelling…" : "Cancel"}
    </button>
  );
}
