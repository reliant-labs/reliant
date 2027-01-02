import { useInfiniteQuery } from "@tanstack/react-query";
import { StyleSheet, Text, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { chats } from "../lib/chats";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { ChatRow } from "./workspace-sidebar";

/** The archived chats of the list's scope, latest first. Read only while on screen. */
export function ArchivedChats({
  orgId,
  listed,
  projectNames,
  selected,
  open,
}: {
  orgId?: string;
  /** Whether the list's project or group holds a chat. */
  listed: (chat: Chat) => boolean;
  projectNames?: ReadonlyMap<string, string>;
  selected?: string;
  open: (chat: Chat) => void;
}) {
  const c = usePalette();
  const archive = useInfiniteQuery({
    queryKey: ["archived-chats", orgId ?? ""],
    initialPageParam: "",
    queryFn: ({ signal, pageParam }) =>
      chats.listArchivedChats(
        { orgId, pageSize: 50, pageToken: pageParam || undefined },
        { signal },
      ),
    getNextPageParam: (page) => page.nextPageToken || undefined,
  });
  const rows =
    archive.data?.pages.flatMap((page) =>
      page.chats.flatMap(({ chat }) => (chat && listed(chat) ? [chat] : [])),
    ) ?? [];
  const failed = archive.isError;
  return (
    <View>
      {rows.map((chat) => (
        <ChatRow
          key={chat.id}
          chat={chat}
          selected={chat.id === selected}
          open={open}
          projectName={chat.generalChat ? undefined : projectNames?.get(chat.projectId)}
        />
      ))}
      {archive.isPending ? (
        <Text style={[styles.message, { color: c.quiet }]}>Loading archived chats…</Text>
      ) : failed ? (
        <Text accessibilityRole="alert" style={[styles.message, { color: c.quiet }]}>
          Archived chats couldn’t load.
        </Text>
      ) : !rows.length ? (
        <Text style={[styles.message, { color: c.quiet }]}>
          {archive.hasNextPage ? "None among the latest archived chats" : "No archived chats"}
        </Text>
      ) : null}
      {failed ? (
        <Action
          label="Retry"
          colors={c}
          onPress={() =>
            void (archive.isFetchNextPageError ? archive.fetchNextPage() : archive.refetch())
          }
        />
      ) : archive.hasNextPage ? (
        <Action
          label={archive.isFetchingNextPage ? "Loading…" : "Show more"}
          colors={c}
          disabled={archive.isFetchingNextPage}
          onPress={() => void archive.fetchNextPage()}
        />
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({ message: { paddingHorizontal: 12, paddingVertical: 12 } });
