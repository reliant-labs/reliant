import { chatPlacementAction } from "@reliantlabs/app-core/chat-placement";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useEffectEvent, useState, type ReactNode } from "react";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import type { ListProjectsResponse } from "../gen/reliant/v1/project_pb";
import { WorktreeStatus, type Worktree } from "../gen/reliant/v1/worktree_pb";
import type { WorkspaceAttempt } from "../lib/branch-workspace";
import { worktrees } from "../lib/chats";
import type { ChatNotice } from "../lib/use-chat-commands";
import type { MenuItem } from "./action-menu";
import { BranchSheet } from "./branch-sheet";
import type { PlacementHost } from "./placement-parts";
import { ContinueChatSheet, MoveChatSheet } from "./project-sheets";

const WATCH_MS = 3_000;
/** As long as the server gives a workspace to be set up. */
const WATCH_FOR_MS = 10 * 60_000;

type Sheet =
  | { kind: "move" | "continue"; chat: Chat }
  | { kind: "branch"; chat: Chat; messageId: string };

/** Where a chat goes: branched into a workspace, moved to a project, or continued in one. */
export function useChatPlacement(
  host: PlacementHost,
  branchInPlace: (chatId: string, messageId: string) => void,
): {
  branch: (chat: Chat, messageId: string) => void;
  items: (chat: Chat) => MenuItem[];
  element: ReactNode;
} {
  const client = useQueryClient();
  const [sheet, setSheet] = useState<Sheet>();
  // Outlive their sheets, so trying again later repeats the same request.
  const [workspaceAttempts] = useState(() => new Set<WorkspaceAttempt>());
  const [continueAttempts] = useState(() => new Map<string, string>());
  const [settingUp, setSettingUp] = useState<
    { branchId: string; workspace: Worktree; notice: ChatNotice }[]
  >([]);
  const close = () => setSheet(undefined);

  function branch(chat: Chat, messageId: string) {
    const project = client
      .getQueryData<ListProjectsResponse>(["projects"])
      ?.projects.find(({ id }) => id === chat.projectId);
    // Without a git checkout there are no workspaces to choose between.
    if (project && (project.noCheckout || !project.isGitRepo)) branchInPlace(chat.id, messageId);
    else setSheet({ kind: "branch", chat, messageId });
  }

  function branched(from: Chat, next: Chat, workspace: Worktree) {
    const name = workspace.isMain ? "the main workspace" : `workspace “${workspace.name}”`;
    const creating = workspace.status === WorktreeStatus.CREATING;
    const open = host.isOpen(from.id);
    const reach = { label: "Open", onPress: () => host.show(next) };
    const notice: ChatNotice = creating
      ? {
          message: `Branch created in ${name}, which is still being set up. Wait before you send.`,
          pending: true,
          action: open ? { label: "Dismiss", onPress: () => {} } : reach,
        }
      : open
        ? { message: `You’re in a new branch in ${name}. The original chat is unchanged.` }
        : { message: `Branch created in ${name}`, action: reach };
    if (open) host.show(next);
    host.notify(notice);
    if (creating) setSettingUp((all) => [...all, { branchId: next.id, workspace, notice }]);
  }

  function settled(
    { branchId, workspace, notice }: (typeof settingUp)[number],
    row: Worktree | undefined,
  ) {
    setSettingUp((all) => all.filter((item) => item.branchId !== branchId));
    void client.invalidateQueries({ queryKey: ["chat-worktrees", workspace.projectId] });
    if (row?.status === WorktreeStatus.FAILED) {
      const reason = row.failureReason.replace(/\.$/, "") || "setting it up did not finish";
      host.notify({
        message: `Couldn’t create workspace “${workspace.name}”: ${reason}. The chat branched into it can’t use its files. Branch again from the original chat.`,
        failed: true,
      });
      return;
    }
    // Good news replaces only the wait for it, never something said since.
    host.notify((current) =>
      current === notice
        ? {
            message: row
              ? `Workspace “${workspace.name}” is ready.`
              : `Workspace “${workspace.name}” is taking longer than usual to set up.`,
            action: notice.action?.label === "Open" ? notice.action : undefined,
          }
        : current,
    );
  }

  function items(chat: Chat): MenuItem[] {
    const placement = chatPlacementAction(chat);
    if (!placement) return [];
    return [
      {
        label: placement.label,
        icon: placement.kind === "move" ? "folder" : "folder.badge.plus",
        onPress: () => setSheet({ kind: placement.kind, chat }),
      },
    ];
  }

  const element = (
    <>
      {settingUp.map((item) => (
        <WorkspaceWatch
          key={item.branchId}
          id={item.workspace.id}
          onSettled={(row) => settled(item, row)}
        />
      ))}
      {sheet?.kind === "branch" ? (
        <BranchSheet
          chat={sheet.chat}
          messageId={sheet.messageId}
          host={host}
          attempts={workspaceAttempts}
          onInPlace={() => branchInPlace(sheet.chat.id, sheet.messageId)}
          onBranched={(next, workspace) => branched(sheet.chat, next, workspace)}
          onClose={close}
        />
      ) : sheet?.kind === "move" ? (
        <MoveChatSheet chat={sheet.chat} host={host} onClose={close} />
      ) : sheet ? (
        <ContinueChatSheet
          chat={sheet.chat}
          host={host}
          attempts={continueAttempts}
          onClose={close}
        />
      ) : null}
    </>
  );
  return { branch, items, element };
}

/** Workspaces are set up after the server answers: this tells how it ended. */
function WorkspaceWatch({
  id,
  onSettled,
}: {
  id: string;
  /** With no workspace when it took too long to tell. */
  onSettled: (workspace?: Worktree) => void;
}) {
  const settle = useEffectEvent(onSettled);
  useEffect(() => {
    const until = Date.now() + WATCH_FOR_MS;
    let timer: ReturnType<typeof setTimeout>;
    let live = true;
    const look = async () => {
      // A read that fails is asked again; the phone may only be offline.
      const row = await worktrees.getWorktree({ worktreeId: id }).then(
        ({ worktree }) => worktree,
        () => undefined,
      );
      if (!live) return;
      if (row && row.status !== WorktreeStatus.CREATING) settle(row);
      else if (Date.now() > until) settle();
      else timer = setTimeout(() => void look(), WATCH_MS);
    };
    timer = setTimeout(() => void look(), WATCH_MS);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [id]);
  return null;
}
