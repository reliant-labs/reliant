import { Code, ConnectError } from "@connectrpc/connect";
import { normalizeWorkspaceName } from "@reliantlabs/app-core/workspace-create";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { StyleSheet, Switch, Text, TextInput, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { WorktreeStatus, type Worktree } from "../gen/reliant/v1/worktree_pb";
import {
  makeWorkspace,
  readBranchSource,
  workspaceRequest,
  type WorkspaceAttempt,
} from "../lib/branch-workspace";
import { failure } from "../lib/chat-failure";
import { chats, settings, worktrees } from "../lib/chats";
import { usePalette } from "../lib/theme";
import { timeAgo } from "../shell/screens/time";
import { Action } from "./action";
import { ChatSheet } from "./chat-sheet";
import {
  ActionRow,
  Callout,
  ChoiceRow,
  Failed,
  useSheetChange,
  type PlacementHost,
} from "./placement-parts";

const TITLES = {
  root: "Branch from here",
  new: "Branch to new workspace",
  existing: "Branch to existing workspace",
};

type Change = ReturnType<typeof useSheetChange>;

/** Where a branch of the chat goes: the same workspace, a new one, or another. */
export function BranchSheet({
  chat,
  messageId,
  host,
  attempts,
  onInPlace,
  onBranched,
  onClose,
}: {
  chat: Chat;
  messageId: string;
  host: PlacementHost;
  attempts: Set<WorkspaceAttempt>;
  onInPlace: () => void;
  onBranched: (branch: Chat, workspace: Worktree) => void;
  onClose: () => void;
}) {
  const c = usePalette();
  const [page, setPage] = useState<keyof typeof TITLES>("root");
  const change = useSheetChange(host, chat.id, onClose);
  async function branchInto(workspace: Worktree) {
    const { chat: branch } = await chats.branchChat({
      chatId: chat.id,
      messageId,
      worktreeId: workspace.id,
    });
    if (!branch) throw new Error("Branch unavailable");
    change.finish();
    onBranched(branch, workspace);
  }
  return (
    <ChatSheet
      closeLabel={change.doing ? "Done" : "Cancel"}
      visible
      title={TITLES[page]}
      onClose={change.close}
      onBack={
        page === "root" || change.doing
          ? undefined
          : () => {
              change.clearError();
              setPage("root");
            }
      }
    >
      {page === "root" ? (
        <>
          <Text style={[styles.text, { color: c.quiet }]}>
            A branch is a new chat that starts with everything up to this message. The original
            stays as it is.
          </Text>
          <ActionRow
            icon="arrow.triangle.branch"
            label="Branch in place"
            detail="Keep working in the same workspace"
            onPress={() => {
              onClose();
              onInPlace();
            }}
          />
          <ActionRow
            icon="folder.badge.plus"
            label="Branch to new workspace"
            detail="Work on a separate copy, on its own git branch"
            onPress={() => setPage("new")}
          />
          <ActionRow
            icon="folder"
            label="Branch to existing workspace"
            detail="Pick another workspace in this project"
            onPress={() => setPage("existing")}
          />
        </>
      ) : page === "new" ? (
        <NewWorkspace
          chat={chat}
          messageId={messageId}
          attempts={attempts}
          change={change}
          branchInto={branchInto}
        />
      ) : (
        <ExistingWorkspace chat={chat} change={change} branchInto={branchInto} />
      )}
    </ChatSheet>
  );
}

function NewWorkspace({
  chat,
  messageId,
  attempts,
  change,
  branchInto,
}: {
  chat: Chat;
  messageId: string;
  attempts: Set<WorkspaceAttempt>;
  change: Change;
  branchInto: (workspace: Worktree) => Promise<void>;
}) {
  const c = usePalette();
  const client = useQueryClient();
  // A workspace made earlier for this message, with the chat still to be put in it.
  const [unfinished] = useState(() =>
    [...attempts].find(
      (item) => item.made && item.chatId === chat.id && item.messageId === messageId,
    ),
  );
  const [name, setName] = useState(unfinished?.name ?? "");
  const [copyChoice, setCopyChoice] = useState(unfinished?.copyChanges);
  // Once the workspace is there, only the branch is left to retry.
  const [made, setMade] = useState(!!unfinished);
  const source = useQuery({
    queryKey: ["branch-source", chat.id, chat.worktreeId ?? ""],
    queryFn: ({ signal }) => readBranchSource(chat, signal),
    staleTime: 0,
    gcTime: 0,
    retry: false,
  });
  const preferences = useQuery({
    queryKey: ["new-chat-preferences"],
    queryFn: ({ signal }) => settings.getPreferences({}, { signal }),
  });
  const files = source.data?.changedFiles.length ?? 0;
  const copy = copyChoice ?? preferences.data?.branchCopyUncommittedFilesDefault ?? false;
  const reading = source.isFetching || preferences.isPending;
  const finalName = normalizeWorkspaceName(name);
  const locked = made || !!change.doing;

  function submit() {
    let attempt = [...attempts].find(
      (item) =>
        item.chatId === chat.id &&
        item.messageId === messageId &&
        item.name === finalName &&
        item.copyChanges === copy,
    );
    if (!attempt) {
      attempt = { chatId: chat.id, messageId, name: finalName, copyChanges: copy };
      attempts.add(attempt);
    }
    const current = attempt;
    current.source = source.data ?? current.source;
    const request = workspaceRequest(chat, current);
    void change.change(
      "Creating the workspace…",
      (error) => {
        setMade(!!current.made);
        if (current.made) {
          const reason = failure(error, "");
          return `Workspace “${current.made.name}” was created, but the chat wasn’t branched into it. Try again to use the same workspace.${reason && ` The server said: ${reason}`}`;
        }
        const { code } = ConnectError.from(error);
        if (code === Code.AlreadyExists)
          return `A workspace named “${finalName}” already exists. Use another name, or branch to it as an existing workspace.`;
        if (code === Code.InvalidArgument)
          return "That name can’t be used for a git branch. Try letters, numbers and hyphens.";
        return failure(error, "Couldn’t create the workspace. Try again.");
      },
      async () => {
        const workspace = await makeWorkspace(current, request, () =>
          change.say("Waking up the machine. This can take a minute…"),
        );
        setMade(true);
        void client.invalidateQueries({ queryKey: ["chat-worktrees", chat.projectId] });
        change.say("Branching the chat…");
        await branchInto(workspace);
        attempts.delete(current);
      },
    );
  }

  return (
    <>
      {unfinished && made ? (
        <Callout>
          {`Workspace “${unfinished.name}” was created earlier, but the chat wasn’t branched into it. Try again to use it.`}
        </Callout>
      ) : null}
      <Text style={[styles.text, { color: c.ink }]}>Workspace name</Text>
      <TextInput
        accessibilityLabel="Workspace name"
        autoFocus
        value={name}
        onChangeText={setName}
        editable={!locked}
        autoCapitalize="none"
        autoCorrect={false}
        returnKeyType="done"
        style={[styles.input, { color: c.ink, borderColor: c.border }]}
      />
      <Text style={[styles.text, { color: c.quiet }]}>
        {finalName && finalName !== name
          ? `Its git branch will be “${finalName}”.`
          : "Its new git branch gets the same name."}
        {!source.data
          ? ""
          : source.data.baseBranch
            ? ` It starts from “${source.data.baseBranch}”.`
            : source.data.multiRepo
              ? " It starts from each repository’s default branch."
              : " It starts from the repository’s default branch."}
      </Text>
      {reading && !made ? (
        <Text style={[styles.text, { color: c.quiet }]}>Checking for uncommitted files…</Text>
      ) : (
        <>
          {files ? (
            <View style={styles.toggle}>
              <View style={styles.copy}>
                <Text style={[styles.label, { color: c.ink }]}>Copy uncommitted files</Text>
                <Text style={[styles.text, { color: c.quiet }]}>
                  {files === 1 ? "1 modified or new file" : `${files} modified and new files`}
                </Text>
              </View>
              <Switch
                accessibilityLabel="Copy uncommitted files"
                value={copy}
                onValueChange={setCopyChoice}
                disabled={locked}
                trackColor={{ true: c.action }}
              />
            </View>
          ) : null}
          {!made && (!source.data || source.data.unread) ? (
            <View>
              <Text style={[styles.text, { color: c.quiet }]}>
                {source.data
                  ? "Couldn’t check all of this chat’s workspace, so some uncommitted files may be left out of the new one."
                  : "Couldn’t read this chat’s workspace, which the new one starts from."}
              </Text>
              <Action
                label="Check again"
                colors={c}
                disabled={locked}
                onPress={() => void source.refetch()}
              />
            </View>
          ) : null}
        </>
      )}
      {change.error ? <Failed>{change.error}</Failed> : null}
      <Action
        label={change.doing || (made ? "Try branching again" : "Create and branch")}
        colors={c}
        prominent
        disabled={!finalName || !!change.doing || (!made && (reading || !source.data))}
        onPress={submit}
      />
    </>
  );
}

function ExistingWorkspace({
  chat,
  change,
  branchInto,
}: {
  chat: Chat;
  change: Change;
  branchInto: (workspace: Worktree) => Promise<void>;
}) {
  const c = usePalette();
  const [picked, setPicked] = useState<string>();
  const list = useInfiniteQuery({
    queryKey: ["chat-worktrees", chat.projectId, "branch"],
    initialPageParam: "",
    queryFn: ({ signal, pageParam }) =>
      worktrees.listWorktrees(
        { projectId: chat.projectId, limit: 50, pageToken: pageParam || undefined },
        { signal },
      ),
    getNextPageParam: (page) => page.nextPageToken || undefined,
    refetchOnMount: "always",
  });
  const rows = new Map(
    list.data?.pages
      .flatMap((page) => page.worktrees)
      .filter(
        (row) =>
          !row.deletedAt &&
          row.status !== WorktreeStatus.FAILED &&
          // A chat with no workspace of its own is in the main one.
          (chat.worktreeId ? row.id !== chat.worktreeId : !row.isMain),
      )
      .map((row) => [row.id, row]),
  );
  const workspace = picked ? rows.get(picked) : undefined;
  return (
    <>
      <View accessibilityRole="radiogroup" accessibilityLabel="Workspace">
        {[...rows.values()].map((row) => (
          <ChoiceRow
            key={row.id}
            label={row.isMain ? "Main workspace" : row.name || row.branch}
            detail={[
              row.branch,
              row.status === WorktreeStatus.CREATING
                ? "still being set up"
                : timeAgo(row.lastActive),
            ]
              .filter(Boolean)
              .join(" · ")}
            checked={row.id === picked}
            disabled={!!change.doing}
            onPress={() => setPicked(row.id)}
          />
        ))}
      </View>
      {list.isPending ? (
        <Text style={[styles.text, { color: c.quiet }]}>Loading workspaces…</Text>
      ) : list.isError ? (
        <>
          <Failed>Workspaces couldn’t load.</Failed>
          <Action
            label="Retry"
            colors={c}
            onPress={() => void (list.isFetchNextPageError ? list.fetchNextPage() : list.refetch())}
          />
        </>
      ) : list.hasNextPage ? (
        <Action
          label={list.isFetchingNextPage ? "Loading…" : "Show more"}
          colors={c}
          disabled={list.isFetchingNextPage}
          onPress={() => void list.fetchNextPage()}
        />
      ) : !rows.size ? (
        <Text style={[styles.text, { color: c.quiet }]}>
          This project has no other workspaces. Go back to branch to a new one.
        </Text>
      ) : null}
      {change.error ? <Failed>{change.error}</Failed> : null}
      {rows.size ? (
        <Action
          label={change.doing || "Branch chat"}
          colors={c}
          prominent
          disabled={!workspace || !!change.doing}
          onPress={() => {
            if (workspace)
              void change.change(
                "Branching the chat…",
                "Couldn’t branch this chat. Try again.",
                () => branchInto(workspace),
              );
          }}
        />
      ) : null}
    </>
  );
}

const styles = StyleSheet.create({
  text: { fontSize: 14 },
  label: { fontSize: 16 },
  copy: { flex: 1, minWidth: 0, gap: 2 },
  toggle: { minHeight: 56, flexDirection: "row", alignItems: "center", gap: 12 },
  input: {
    minHeight: 48,
    borderWidth: 1,
    borderRadius: 8,
    paddingHorizontal: 12,
    paddingVertical: 8,
    fontSize: 16,
  },
});
