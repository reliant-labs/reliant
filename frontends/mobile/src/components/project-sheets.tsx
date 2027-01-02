import { Code, ConnectError } from "@connectrpc/connect";
import { canMoveNow, moveTarget } from "@reliantlabs/app-core/chat-placement";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { randomUUID } from "expo-crypto";
import { useState } from "react";
import { StyleSheet, Text, TextInput, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { ProjectInstallState, type Project } from "../gen/reliant/v1/project_pb";
import { chats, projects } from "../lib/chats";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { ChatSheet } from "./chat-sheet";
import { Callout, ChoiceRow, Failed, useSheetChange, type PlacementHost } from "./placement-parts";

/** From this many projects on, a name is faster to type than to find. */
const FILTER_FROM = 7;

type SheetProps = { chat: Chat; host: PlacementHost; onClose: () => void };

/** The chat as it is now: a list row can be behind what it is doing. */
function useCurrentChat(chat: Chat): Chat {
  const details = useQuery({
    queryKey: ["chat-detail", chat.id],
    placeholderData: chat,
    queryFn: async ({ signal }) => {
      const response = await chats.getChat({ chatId: chat.id }, { signal });
      if (response.chat?.id !== chat.id) throw new ConnectError("Chat unavailable", Code.NotFound);
      return response.chat;
    },
    refetchOnMount: "always",
    refetchInterval: (query) => (canMoveNow(query.state.data?.activity) ? false : 5_000),
  });
  return details.data ?? chat;
}

/** The projects a chat can go to: the person's own, in the chat's organization. */
function useOwnProjects(chat: Chat, orgId?: string) {
  const org = chat.orgId || orgId;
  return useQuery({
    queryKey: ["projects", "chat-placement", org ?? ""],
    queryFn: ({ signal }) => projects.listProjects({ orgId: org, limit: 100 }, { signal }),
    select: (data) => data.projects.filter((row) => !row.systemGeneralChat && !row.viewerAccess),
  });
}

function ProjectChoices({
  list,
  exclude,
  selected,
  disabled,
  target,
  empty,
  onPick,
}: {
  list: ReturnType<typeof useOwnProjects>;
  exclude?: string;
  selected?: string;
  disabled: boolean;
  target: (project: Project) => { movable: boolean; hint: string };
  empty: string;
  onPick: (id: string) => void;
}) {
  const c = usePalette();
  const [filter, setFilter] = useState("");
  if (list.isPending)
    return <Text style={[styles.text, { color: c.quiet }]}>Loading your projects…</Text>;
  if (!list.data)
    return (
      <>
        <Failed>Your projects couldn’t load.</Failed>
        <Action label="Retry" colors={c} onPress={() => void list.refetch()} />
      </>
    );
  const all = list.data.filter((project) => project.id !== exclude);
  const needle = filter.trim().toLowerCase();
  // The picked project stays in view: the button below acts on it.
  const rows = all.filter(
    (project) => project.id === selected || project.name.toLowerCase().includes(needle),
  );
  return (
    <>
      {all.length >= FILTER_FROM ? (
        <TextInput
          accessibilityLabel="Filter projects"
          placeholder="Filter projects"
          placeholderTextColor={c.quiet}
          value={filter}
          onChangeText={setFilter}
          autoCapitalize="none"
          autoCorrect={false}
          style={[styles.input, { color: c.ink, borderColor: c.border }]}
        />
      ) : null}
      {rows.length ? (
        <View accessibilityRole="radiogroup" accessibilityLabel="Project">
          {rows.map((project) => {
            const { movable, hint } = target(project);
            return (
              <ChoiceRow
                key={project.id}
                label={project.name || "Untitled project"}
                detail={hint}
                checked={project.id === selected}
                disabled={disabled || !movable}
                onPress={() => onPick(project.id)}
              />
            );
          })}
        </View>
      ) : (
        <Text style={[styles.text, { color: c.quiet }]}>
          {needle ? "No project matches." : empty}
        </Text>
      )}
    </>
  );
}

/** Moves a chat, with its history, to another of the person's projects. */
export function MoveChatSheet({ chat: listed, host, onClose }: SheetProps) {
  const c = usePalette();
  const client = useQueryClient();
  const chat = useCurrentChat(listed);
  const list = useOwnProjects(chat, host.orgId);
  const installs = useQuery({
    queryKey: ["project-installs"],
    queryFn: ({ signal }) => projects.listProjectDaemons({}, { signal }),
    select: (data) =>
      data.projectDaemons.map(({ projectId, daemonId, installState }) => ({
        projectId,
        daemonId,
        installed: installState === ProjectInstallState.INSTALLED,
      })),
  });
  const [picked, setPicked] = useState<string>();
  const change = useSheetChange(host, chat.id, onClose);
  // Until the machines are known nothing is promised; the server still decides.
  const target = (project: Project) =>
    installs.data
      ? moveTarget(installs.data, project.id, chat)
      : { movable: true, hint: installs.isPending ? "Checking your machines…" : "" };
  const project = list.data?.find(
    (row) => row.id === picked && row.id !== chat.projectId && target(row).movable,
  );
  const workspace = chat.worktree && !chat.worktree.isMain ? chat.worktree : undefined;
  const movable = canMoveNow(chat.activity);
  const from = list.data?.find((row) => row.id === chat.projectId)?.name ?? "its project";
  function move(to: Project) {
    void change.change("Moving the chat…", "Couldn’t move the chat. Try again.", async () => {
      const { chat: moved } = await chats.moveChatToProject({
        chatId: chat.id,
        projectId: to.id,
        leaveWorkspace: !!workspace,
      });
      if (!moved) throw new Error("Moved chat unavailable");
      // Later reads of the open chat start from where it now lives.
      client.setQueryData(["chat-detail", chat.id], moved);
      const follow = change.watching() || host.isOpen(chat.id);
      change.finish();
      if (follow) host.show(moved);
      host.notify({
        message: `Moved to ${to.name}`,
        action: follow ? undefined : { label: "Open", onPress: () => host.show(moved) },
      });
    });
  }
  return (
    <ChatSheet
      visible
      title="Move to project"
      closeLabel={change.doing ? "Done" : "Cancel"}
      onClose={change.close}
    >
      <Text style={[styles.text, { color: c.quiet }]}>
        The chat keeps its history and continues in the project you pick. Paths from earlier
        messages belong to the old project; the assistant is told so.
      </Text>
      {movable ? null : (
        <Callout>This chat is busy. Wait for it to finish, or stop it, before moving it.</Callout>
      )}
      {workspace ? (
        <Callout>
          {`This chat runs in workspace “${workspace.branch || workspace.name}”, which stays with ${from}. The chat leaves it and continues in the new project’s main checkout.`}
        </Callout>
      ) : null}
      <ProjectChoices
        list={list}
        exclude={chat.projectId}
        selected={picked}
        disabled={!!change.doing}
        target={target}
        empty="You have no other project to move this chat to."
        onPick={setPicked}
      />
      {change.error ? <Failed>{change.error}</Failed> : null}
      <Action
        label={change.doing || (workspace ? "Leave workspace and move" : "Move")}
        colors={c}
        prominent
        disabled={!project || !movable || !!change.doing}
        onPress={() => {
          if (project) move(project);
        }}
      />
    </ChatSheet>
  );
}

/** Starts a project chat from the text of a chat that has no project. */
export function ContinueChatSheet({
  chat: listed,
  host,
  attempts,
  onClose,
}: SheetProps & { attempts: Map<string, string> }) {
  const c = usePalette();
  const chat = useCurrentChat(listed);
  const list = useOwnProjects(chat, host.orgId);
  const [picked, setPicked] = useState<string>();
  const change = useSheetChange(host, chat.id, onClose);
  const project = list.data?.find((row) => row.id === picked);
  const ready = canMoveNow(chat.activity);
  function start(to: Project) {
    // The same id returns the chat an unanswered try already made. Anything
    // said since makes it another copy.
    const scope = JSON.stringify([chat.id, to.id, chat.lastMessageAt ?? ""]);
    const continuationId = attempts.get(scope) ?? randomUUID();
    attempts.set(scope, continuationId);
    void change.change(
      "Creating the chat…",
      "Couldn’t continue in this project. Try again.",
      async () => {
        const { chat: next } = await chats.continueChatInProject({
          chatId: chat.id,
          projectId: to.id,
          continuationId,
        });
        if (!next) throw new Error("The new chat was not returned");
        attempts.delete(scope);
        const follow = change.watching() || host.isOpen(chat.id);
        change.finish();
        if (follow) host.show(next);
        host.notify(
          follow
            ? { message: `You’re in a new chat in ${to.name}. Nothing runs until you send.` }
            : {
                message: `New chat created in ${to.name}`,
                action: { label: "Open", onPress: () => host.show(next) },
              },
        );
      },
    );
  }
  return (
    <ChatSheet
      visible
      title="Continue in a project"
      closeLabel={change.doing ? "Done" : "Cancel"}
      onClose={change.close}
    >
      <Text style={[styles.text, { color: c.quiet }]}>
        This creates a separate project chat with a copy of the visible conversation text.
        Attachments and tool activity are not copied. The original stays unchanged, and nothing runs
        until you send a message.
      </Text>
      {ready ? null : (
        <Callout>
          This chat is busy. Wait for it to finish, or stop it, before continuing it in a project.
        </Callout>
      )}
      <ProjectChoices
        list={list}
        selected={picked}
        disabled={!!change.doing}
        target={({ noCheckout }) => ({
          movable: true,
          hint: noCheckout ? "No checkout, so its chats can’t use project files" : "",
        })}
        empty="You have no projects yet."
        onPick={setPicked}
      />
      {change.error ? <Failed>{change.error}</Failed> : null}
      <Action
        label={change.doing || "Create project chat"}
        colors={c}
        prominent
        disabled={!project || !ready || !!change.doing}
        onPress={() => {
          if (project) start(project);
        }}
      />
    </ChatSheet>
  );
}

const styles = StyleSheet.create({
  text: { fontSize: 14 },
  input: {
    minHeight: 48,
    borderWidth: 1,
    borderRadius: 8,
    paddingHorizontal: 12,
    paddingVertical: 8,
    fontSize: 16,
  },
});
