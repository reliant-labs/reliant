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
 * As a `link` (the composer), a chat that cannot move while another machine is
 * connected says why instead, and for a project missing there links to where
 * it is added. Otherwise it renders nothing when there is nothing to offer, so
 * a surface can always mount it beside its other exits.
 */

import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { ArrowRightLeft } from "lucide-react";
import { toast } from "sonner";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { useDaemonList } from "@/hooks/useOnboardingQueries";
import { useProjectDaemonInstalls } from "@/hooks/project-queries";
import { useWorktreeById } from "@/hooks/worktree-queries";
import { chatMoveBlock, chatMoveTarget, installedDaemonIds, type ChatMoveBlock } from "@/lib/chatMachine";
import { machineDisplayName, machineDisplayNameOr, type NameableMachine } from "@/lib/machineName";
import { projectPath } from "@/lib/paths";
import { useChatStore } from "@/store/chatStore";
import { cn } from "@/lib/utils";

const MOVED = "Its terminal, files and next turn run there.";
const MOVED_DETAIL = {
  held: "Your waiting message should run there within a few minutes.",
  queued: "Send any message to continue there: the queued one still waits for the old machine.",
};

function MoveBlockedNote({ block, projectId }: { block: ChatMoveBlock<NameableMachine>; projectId: string | undefined }) {
  if (block.reason === "workspace") {
    return (
      <span data-testid="move-chat-blocked">
        This chat can&apos;t move: its workspace is only on {machineDisplayNameOr(block.owner, "another machine")}.
      </span>
    );
  }
  const [only, ...others] = block.connected;
  return (
    <span data-testid="move-chat-blocked">
      {only && others.length === 0
        ? `${machineDisplayName(only)} is connected but doesn't have this project.`
        : "None of your connected machines has this project."}
      {projectId && (
        <>
          {" "}
          <Link to={projectPath(projectId, "settings")} className="font-medium text-primary-ink hover:underline">
            Add it
          </Link>
        </>
      )}
    </span>
  );
}

interface MoveChatToMachineButtonProps {
  chatId: string;
  projectId: string | undefined;
  /** The chat's workspace; a branch workspace moves only to the machine that owns it. */
  worktreeId?: string;
  /** The offline machine the chat is on. */
  fromDaemonId: string | undefined;
  /**
   * The chat's unanswered message is waiting for the offline machine: `held`
   * by a live run, which reads the chat's machine again at its next check, or
   * `queued` after its run ended, for the machine that run waited for. A
   * queued one does not follow the chat; any new message picks it up.
   */
  waitingMessage?: "held" | "queued";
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
  waitingMessage,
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
  const installedOn = installedDaemonIds(installs.data ?? [], projectId);
  const owner = workspace && !workspace.is_main ? workspace.daemon_id : undefined;
  const target = chatMoveTarget(daemons ?? [], fromDaemonId, installedOn, owner);
  if (!target) {
    const block = variant === "link" ? chatMoveBlock(daemons ?? [], fromDaemonId, installedOn, owner) : undefined;
    return block ? <MoveBlockedNote block={block} projectId={projectId} /> : null;
  }
  const name = machineDisplayName(target);

  const move = async () => {
    setMoving(true);
    try {
      await useChatStore.getState().connectChatToMachine(chatId, target.daemonId);
      toast.success(`Moved this chat to ${name}`, {
        description: waitingMessage ? MOVED_DETAIL[waitingMessage] : MOVED,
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
