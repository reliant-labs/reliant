// Copyright (c) 2025 Reliant Labs

/**
 * "Move this chat to <machine>": the way out for a chat whose machine is
 * offline for good while another of the user's machines, connected now, has
 * the project (lib/chatMachine `chatMoveTarget`).
 *
 * The case it exists for: a laptop that registered again as a new machine
 * (prod 2026-12-10) left its chats pinned to the old identity. The terminal
 * then waited on it forever and "Try again" repeated the same failure, while
 * the laptop was online the whole time under its new identity. Moving is the
 * existing SetChatDaemon (chatStore.connectChatToMachine), the same write the
 * machine picker makes; nothing is moved automatically.
 *
 * Renders nothing when there is nothing to offer, so a surface can always
 * mount it beside its other exits.
 */

import { useState } from "react";
import { ArrowRightLeft } from "lucide-react";
import { toast } from "sonner";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { useDaemonList } from "@/hooks/useOnboardingQueries";
import { useProjectDaemonInstalls } from "@/hooks/project-queries";
import { useWorktreeById } from "@/hooks/worktree-queries";
import { chatMoveTarget, installedDaemonIds } from "@/lib/chatMachine";
import { machineDisplayName } from "@/lib/machineName";
import { useChatStore } from "@/store/chatStore";
import { cn } from "@/lib/utils";

interface MoveChatToMachineButtonProps {
  chatId: string;
  projectId: string | undefined;
  /** The chat's workspace; a branch workspace moves only to the machine that owns it. */
  worktreeId?: string;
  /** The offline machine the chat is on. */
  fromDaemonId: string | undefined;
  /** Called once the chat is on the new machine, e.g. to retry what failed. */
  onMoved?: () => void;
  /** `button` on a card of its own (the terminal); `link` in a line of text exits (the composer). */
  variant?: "button" | "link";
}

export function MoveChatToMachineButton({
  chatId,
  projectId,
  worktreeId,
  fromDaemonId,
  onMoved,
  variant = "button",
}: MoveChatToMachineButtonProps) {
  const { data: daemons } = useDaemonList();
  // The installs are read only once the chat's machine is gone for good.
  const from = daemons?.find((d) => d.daemonId === fromDaemonId);
  const fromOffline = from?.status === DaemonStatus.DISCONNECTED || from?.status === DaemonStatus.FAILED;
  const installs = useProjectDaemonInstalls(fromOffline && !!projectId);
  // The workspace decides where the chat may go: anywhere the project is for
  // the main checkout, only its owner for a branch workspace (chatMoveTarget).
  // Nothing is offered until its row is read.
  const workspace = useWorktreeById(fromOffline ? worktreeId : undefined);
  const [moving, setMoving] = useState(false);
  if (worktreeId && !workspace) return null;
  const target = chatMoveTarget(
    daemons ?? [],
    fromDaemonId,
    installedDaemonIds(installs.data ?? [], projectId),
    workspace && !workspace.is_main ? workspace.daemon_id : undefined,
  );
  if (!target) return null;
  const name = machineDisplayName(target);

  const move = async () => {
    setMoving(true);
    try {
      await useChatStore.getState().connectChatToMachine(chatId, target.daemonId);
      toast.success(`Moved this chat to ${name}`, {
        description: "Its terminal, files and next turn run there.",
      });
      onMoved?.();
    } catch (err) {
      toast.error(`Could not move this chat to ${name}`, {
        description: err instanceof Error ? err.message : undefined,
      });
    } finally {
      setMoving(false);
    }
  };

  return (
    <button
      type="button"
      onClick={() => void move()}
      disabled={moving}
      data-testid="move-chat-to-machine"
      className={cn(
        "inline-flex items-center gap-1.5 whitespace-nowrap font-medium disabled:opacity-60",
        variant === "button"
          ? "rounded-md bg-primary px-2.5 py-1 text-xs text-primary-foreground transition-opacity hover:opacity-90"
          : "text-primary-ink hover:underline",
      )}
    >
      {variant === "button" && <ArrowRightLeft className="h-3 w-3" aria-hidden="true" />}
      {moving ? `Moving to ${name}…` : `Move this chat to ${name}`}
    </button>
  );
}
