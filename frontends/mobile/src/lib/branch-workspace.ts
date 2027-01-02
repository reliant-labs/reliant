import type { MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  DEFAULT_COPY_PATHS,
  repoPathToWorkspacePath,
} from "@reliantlabs/app-core/workspace-create";
import { randomUUID } from "expo-crypto";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import {
  WorktreeStatus,
  type CreateWorktreeRequestSchema,
  type Worktree,
} from "../gen/reliant/v1/worktree_pb";
import { repos, worktrees } from "./chats";
import { retryAcrossWake } from "./machine-wake";

/** A machine that does not answer must not hold the form for long. */
const STATUS_TIMEOUT_MS = 10_000;

export type BranchSource = {
  worktreeId?: string;
  /** The git branch the new one starts from; none leaves each repository its default. */
  baseBranch?: string;
  multiRepo: boolean;
  /** Uncommitted files, as paths from the workspace root. */
  changedFiles: string[];
  /** Whether some repository could not say what is uncommitted. */
  unread: boolean;
};

/** The workspace a chat is in now: what a new workspace for its branch starts from. */
export async function readBranchSource(chat: Chat, signal?: AbortSignal): Promise<BranchSource> {
  const { projectId } = chat;
  const worktreeId =
    chat.worktreeId ||
    (await worktrees.listWorktrees({ projectId, mainOnly: true, limit: 1 }, { signal }))
      .worktrees[0]?.id;
  const { repos: listed } = await repos.listRepos({ projectId }, { signal });
  // No registered repository: the workspace root is the one there is.
  const targets = listed.length ? listed : [{ id: "", relativePath: "" }];
  // Each repository is asked by itself: its paths are relative to it.
  const statuses = worktreeId
    ? await Promise.all(
        targets.map((repo) =>
          worktrees
            .getWorktreeGitStatus(
              { worktreeId, repoId: repo.id },
              { signal, timeoutMs: STATUS_TIMEOUT_MS },
            )
            .catch(() => undefined),
        ),
      )
    : [];
  signal?.throwIfAborted();
  const changed = new Set<string>();
  statuses.forEach((status, index) => {
    for (const file of [
      ...(status?.modifiedFiles ?? []),
      ...(status?.stagedFiles ?? []),
      ...(status?.untrackedFiles ?? []),
    ])
      changed.add(repoPathToWorkspacePath(targets[index].relativePath, file));
  });
  const multiRepo = targets.length > 1;
  const branch = statuses[0]?.branch || chat.worktree?.branch;
  return {
    worktreeId,
    // A detached checkout answers "HEAD", which elsewhere names another commit.
    baseBranch: multiRepo || branch === "HEAD" ? undefined : branch || undefined,
    multiRepo,
    changedFiles: [...changed],
    unread: !statuses.length || statuses.some((status) => !status),
  };
}

type WorkspaceRequest = MessageInitShape<typeof CreateWorktreeRequestSchema>;

/** A workspace asked for, kept until the chat is in it, so a retry never makes another. */
export type WorkspaceAttempt = {
  chatId: string;
  messageId: string;
  name: string;
  copyChanges: boolean;
  /** What it was first asked for from, in case that can’t be read again. */
  source?: BranchSource;
  key?: string;
  made?: Worktree;
};

export function workspaceRequest(
  chat: Chat,
  { name, copyChanges, source }: WorkspaceAttempt,
): WorkspaceRequest {
  return {
    projectId: chat.projectId,
    name,
    branch: name,
    baseBranch: source?.baseBranch,
    // The branch runs on the machine that holds its workspace, so the
    // workspace is made on the one this chat runs on.
    chatId: chat.id,
    sourceWorktreeId: source?.worktreeId || chat.worktreeId || undefined,
    copyFiles: [
      ...new Set([...DEFAULT_COPY_PATHS, ...(copyChanges ? (source?.changedFiles ?? []) : [])]),
    ],
    force: false,
  };
}

const usable = (row: Worktree | undefined) =>
  !!row && !row.deletedAt && row.status !== WorktreeStatus.FAILED;

/** The attempt's workspace: the one already made, if it is still good, or a new one. */
export async function makeWorkspace(
  attempt: WorkspaceAttempt,
  request: WorkspaceRequest,
  onWaking: () => void,
): Promise<Worktree> {
  if (attempt.made) {
    const { worktree } = await worktrees
      .getWorktree({ worktreeId: attempt.made.id })
      .catch((error) => {
        if (ConnectError.from(error).code === Code.NotFound) return { worktree: undefined };
        throw error;
      });
    if (worktree && usable(worktree)) return (attempt.made = worktree);
    attempt.made = undefined;
    attempt.key = undefined;
  }
  const create = async () => {
    const idempotencyKey = (attempt.key ??= randomUUID());
    const { worktree } = await retryAcrossWake(
      () => worktrees.createWorktree({ ...request, idempotencyKey }),
      onWaking,
    );
    if (!worktree?.id) throw new Error("No workspace returned");
    return worktree;
  };
  let worktree = await create();
  if (!usable(worktree)) {
    // An earlier try whose answer was lost, and which then failed. Its key
    // returns that failure for good, so a new workspace needs a new key.
    attempt.key = undefined;
    worktree = await create();
  }
  return (attempt.made = worktree);
}
