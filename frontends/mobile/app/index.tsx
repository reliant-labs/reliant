import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import {
  Keyboard,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  View,
  useWindowDimensions,
} from "react-native";
import { SafeAreaView, useSafeAreaInsets } from "react-native-safe-area-context";

import { Action } from "../src/components/action";
import { AgentHistory } from "../src/components/agent-history";
import { Conversation } from "../src/components/conversation";
import { ChatInbox, useChatInbox } from "../src/components/inbox";
import { LibraryFooter } from "../src/components/library-footer";
import { NativeIcon, NativeIconButton } from "../src/components/native-icon";
import { NewChat } from "../src/components/new-chat";
import { ReadOnlyLanding } from "../src/components/read-only-landing";
import type { Chat } from "../src/gen/reliant/v1/chat_pb";
import { useAuth } from "../src/lib/auth/use-auth";
import { chatLayout } from "../src/lib/chat-layout";
import { chats } from "../src/lib/chats";
import type { ReviewFocus } from "../src/lib/inbox-item";
import { loadLastConversation, saveLastConversation } from "../src/lib/last-conversation";
import { subscribeNotificationTarget } from "../src/lib/notification-routing";
import { usePalette } from "../src/lib/theme";

type Screen = "conversation" | "new" | "library";
type Library = "history" | "inbox";

export default function HomeScreen() {
  const { isAuthenticated, identity, logout } = useAuth();
  const colors = usePalette();
  if (!isAuthenticated) return <View style={{ flex: 1, backgroundColor: colors.background }} />;
  const subject = identity.subject ?? "";
  const readOnly = !!identity.readOnly;
  // Local/mock sessions retain their existing storage key. Cloud sessions are
  // partitioned by both account and organization.
  const scope = readOnly ? JSON.stringify([subject, identity.orgId ?? ""]) : subject;
  return <Agents key={scope} subject={scope} readOnly={readOnly} logout={() => void logout()} />;
}

function Agents({
  logout,
  subject,
  readOnly,
}: {
  logout: () => void;
  subject: string;
  readOnly: boolean;
}) {
  const { width } = useWindowDimensions();
  const { left, right } = useSafeAreaInsets();
  const { split, listWidth } = chatLayout(width - left - right);
  const c = usePalette();
  const [screen, setScreen] = useState<Screen>("new");
  const [returnTo, setReturnTo] = useState<Exclude<Screen, "library">>("new");
  const [library, setLibrary] = useState<Library>("history");
  const [sidebarExpanded, setSidebarExpanded] = useState(true);
  const [selected, setSelected] = useState<Chat>();
  const [review, setReview] = useState<{ focus: ReviewFocus }>();
  const [newForm, setNewForm] = useState(0);
  const [opening, setOpening] = useState(false);
  const [openError, setOpenError] = useState<string>();
  const intent = useRef(0);
  const pending = useRef<AbortController>(null);
  const client = useQueryClient();
  const recent = useQuery({
    queryKey: ["recent-chats"],
    queryFn: ({ signal }) => chats.listChats({ limit: 40 }, { signal }),
    refetchInterval: 15_000,
    refetchOnWindowFocus: true,
  });
  const inbox = useChatInbox(!readOnly);
  const attentionCount = readOnly
    ? 0
    : (inbox.data?.items.filter((item) => item.chatId).length ?? 0);

  const stopOpening = useCallback(() => {
    intent.current++;
    pending.current?.abort();
    pending.current = null;
    setOpening(false);
    setOpenError(undefined);
  }, []);
  const showChat = useCallback(
    (chat: Chat, focus?: ReviewFocus) => {
      stopOpening();
      Keyboard.dismiss();
      setSelected(chat);
      setReview(focus ? { focus } : undefined);
      setReturnTo("conversation");
      setScreen("conversation");
      if (subject) void saveLastConversation(subject, chat.id);
    },
    [stopOpening, subject],
  );
  const openChat = useCallback(
    (chatId: string, options?: { quietly?: boolean; focus?: ReviewFocus }) => {
      const { quietly = false, focus } = options ?? {};
      stopOpening();
      const request = new AbortController();
      pending.current = request;
      setOpening(!quietly);
      void chats
        .getChat({ chatId }, { signal: request.signal })
        .then(({ chat }) => {
          if (request.signal.aborted) return;
          if (!chat || chat.id !== chatId) throw new Error("Chat unavailable");
          showChat(chat, focus);
        })
        .catch(() => {
          if (!request.signal.aborted && !quietly)
            setOpenError("Couldn’t open that chat. It may no longer be available.");
        })
        .finally(() => {
          if (pending.current === request) {
            pending.current = null;
            setOpening(false);
          }
        });
    },
    [showChat, stopOpening],
  );
  const showLibrary = useCallback(
    (tab: Library, revealSidebar = false) => {
      stopOpening();
      Keyboard.dismiss();
      if (revealSidebar) setSidebarExpanded(true);
      setLibrary(tab);
      setScreen("library");
    },
    [stopOpening],
  );
  useEffect(() => {
    let disposed = false;
    const initialIntent = intent.current;
    const unsubscribe = subscribeNotificationTarget((target) => {
      if (target.kind === "chat") openChat(target.chatId);
      else if (!readOnly) showLibrary("inbox", true);
    });
    if (subject)
      void loadLastConversation(subject).then((id) => {
        if (!disposed && id && initialIntent === intent.current) openChat(id, { quietly: true });
      });
    return () => {
      disposed = true;
      unsubscribe();
      pending.current?.abort();
    };
  }, [openChat, showLibrary, subject, readOnly]);

  function showNew() {
    stopOpening();
    Keyboard.dismiss();
    setReturnTo("new");
    setScreen("new");
  }
  function started(chat: Chat) {
    showChat(chat);
    setNewForm((n) => n + 1);
    void client.invalidateQueries({ queryKey: ["recent-chats"] });
  }

  // Keep detail children at fixed keyed positions. History and geometry changes
  // may hide the active conversation but never recreate its composer or stream.
  const detail = screen === "library" ? returnTo : screen;
  const libraryVisible = split ? sidebarExpanded : screen === "library";
  const detailVisible = split || screen !== "library";

  function toggleSidebar() {
    // Clear the compact Library route when hiding the wide rail so folding
    // down to one pane still shows the conversation instead of History.
    if (sidebarExpanded && screen === "library") setScreen(returnTo);
    setSidebarExpanded((expanded) => !expanded);
  }
  const currentTitle =
    recent.data?.chats.find(({ id }) => id === selected?.id)?.title || selected?.title;
  return (
    <SafeAreaView
      style={[
        styles.root,
        { backgroundColor: screen === "library" && !split ? c.rail : c.background },
      ]}
    >
      {opening || openError ? (
        <View style={[styles.banner, { borderColor: c.border }]}>
          <Text
            accessibilityLiveRegion="polite"
            style={{ flex: 1, color: openError ? c.danger : c.quiet }}
          >
            {openError ?? "Opening chat…"}
          </Text>
          {openError ? (
            <Action label="Dismiss" colors={c} onPress={() => setOpenError(undefined)} />
          ) : null}
        </View>
      ) : null}
      <KeyboardAvoidingView
        behavior={Platform.OS === "ios" && detailVisible ? "padding" : undefined}
        style={styles.shell}
      >
        <View
          style={[
            styles.sidebar,
            { backgroundColor: c.rail, borderColor: c.border },
            split && { width: listWidth, flex: 0, borderRightWidth: StyleSheet.hairlineWidth },
            !libraryVisible && styles.hidden,
          ]}
        >
          <View style={styles.railHeader}>
            <Text accessibilityRole="header" style={[styles.brand, { color: c.ink }]}>
              Agents
            </Text>
            <View style={styles.railActions}>
              {!readOnly ? (
                <NativeIconButton name="square.and.pencil" label="New chat" onPress={showNew} />
              ) : null}
              {!split ? (
                <NativeIconButton
                  name="xmark"
                  label={
                    returnTo === "conversation"
                      ? "Back to conversation"
                      : readOnly
                        ? "Back to projects"
                        : "Back to new chat"
                  }
                  onPress={() => {
                    stopOpening();
                    Keyboard.dismiss();
                    setScreen(returnTo);
                  }}
                />
              ) : null}
            </View>
          </View>
          <View style={[styles.tabs, { backgroundColor: c.surface }]} accessibilityRole="tablist">
            {(readOnly ? (["history"] as const) : (["history", "inbox"] as const)).map((tab) => (
              <Pressable
                key={tab}
                accessibilityRole="tab"
                accessibilityLabel={
                  tab === "history"
                    ? "History"
                    : attentionCount
                      ? `Inbox, ${attentionCount} pending`
                      : "Inbox"
                }
                accessibilityState={{ selected: library === tab }}
                onPress={() => setLibrary(tab)}
                style={[styles.tab, library === tab && { backgroundColor: c.background }]}
              >
                <NativeIcon
                  name={tab === "history" ? "clock" : "tray"}
                  size={15}
                  color={library === tab ? c.ink : c.quiet}
                />
                <Text style={[styles.tabText, { color: library === tab ? c.ink : c.quiet }]}>
                  {tab === "history" ? "History" : "Inbox"}
                </Text>
                {tab === "inbox" && attentionCount ? (
                  <Text
                    style={[
                      styles.count,
                      { color: c.attention, backgroundColor: c.attentionSurface },
                    ]}
                  >
                    {attentionCount}
                  </Text>
                ) : null}
              </Pressable>
            ))}
          </View>
          <View style={[styles.pane, library !== "history" && styles.hidden]}>
            <AgentHistory
              chats={recent.data?.chats ?? []}
              selected={selected?.id}
              loading={recent.isPending}
              fetching={recent.isRefetching}
              failed={recent.isError}
              refresh={() => void recent.refetch()}
              open={showChat}
              onNew={readOnly ? undefined : showNew}
            />
          </View>
          {!readOnly && library === "inbox" ? (
            <ChatInbox openChat={(id, focus) => openChat(id, { focus })} query={inbox} />
          ) : null}
          <LibraryFooter logout={logout} />
        </View>
        <View style={[styles.pane, !detailVisible && styles.hidden]}>
          <View style={styles.appBar}>
            <View style={styles.libraryButton}>
              <NativeIconButton
                name={split ? "sidebar.leading" : "line.3.horizontal"}
                label={
                  split
                    ? sidebarExpanded
                      ? "Hide sidebar"
                      : "Show sidebar"
                    : readOnly
                      ? "History"
                      : "History and Inbox"
                }
                expanded={split ? sidebarExpanded : undefined}
                hint={
                  attentionCount && !libraryVisible
                    ? `${attentionCount} pending in Inbox`
                    : undefined
                }
                onPress={split ? toggleSidebar : () => showLibrary(library)}
              />
              {attentionCount && !libraryVisible ? (
                <View
                  pointerEvents="none"
                  style={[
                    styles.indicator,
                    { backgroundColor: c.action, borderColor: c.background },
                  ]}
                />
              ) : null}
            </View>
            <Text
              numberOfLines={1}
              accessibilityRole="header"
              style={[styles.detailTitle, { color: c.ink }, !split && styles.centerTitle]}
            >
              {detail === "new"
                ? readOnly
                  ? "Projects"
                  : "New chat"
                : currentTitle || "Conversation"}
            </Text>
            {detail === "conversation" && !libraryVisible && !readOnly ? (
              <NativeIconButton name="square.and.pencil" label="New chat" onPress={showNew} />
            ) : detail === "new" && selected ? (
              <NativeIconButton
                name="xmark"
                label="Back to conversation"
                onPress={() => showChat(selected)}
              />
            ) : !split ? (
              <View style={styles.barBalance} />
            ) : null}
          </View>
          <View style={[styles.pane, detail !== "new" && styles.hidden]}>
            {readOnly ? <ReadOnlyLanding /> : <NewChat key={newForm} onStart={started} />}
          </View>
          {selected ? (
            <View style={[styles.pane, detail !== "conversation" && styles.hidden]}>
              <Conversation key={selected.id} chat={selected} review={review} readOnly={readOnly} />
            </View>
          ) : null}
        </View>
      </KeyboardAvoidingView>
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1 },
  shell: { flex: 1, flexDirection: "row" },
  sidebar: { flex: 1, minWidth: 0, minHeight: 0 },
  pane: { flex: 1, minWidth: 0, minHeight: 0 },
  hidden: { display: "none" },
  railHeader: {
    minHeight: 62,
    flexDirection: "row",
    justifyContent: "space-between",
    alignItems: "center",
    paddingHorizontal: 16,
    paddingVertical: 6,
    gap: 8,
  },
  brand: { fontSize: 30, letterSpacing: -0.85, fontWeight: "700" },
  railActions: { flexDirection: "row", gap: 2 },
  tabs: {
    flexDirection: "row",
    gap: 2,
    marginHorizontal: 16,
    marginBottom: 6,
    padding: 2,
    borderRadius: 13,
  },
  tab: {
    minHeight: 44,
    flex: 1,
    justifyContent: "center",
    alignItems: "center",
    flexDirection: "row",
    gap: 6,
    borderRadius: 12,
    paddingHorizontal: 8,
  },
  tabText: { fontSize: 14, fontWeight: "600" },
  count: {
    fontSize: 12,
    fontWeight: "700",
    borderRadius: 8,
    paddingHorizontal: 6,
    overflow: "hidden",
  },
  appBar: {
    minHeight: 52,
    flexDirection: "row",
    alignItems: "center",
    paddingHorizontal: 14,
    gap: 6,
  },
  detailTitle: { flex: 1, fontSize: 17, fontWeight: "600", marginHorizontal: 6 },
  centerTitle: { textAlign: "center" },
  barBalance: { width: 44 },
  libraryButton: { position: "relative" },
  indicator: {
    position: "absolute",
    top: 5,
    right: 4,
    width: 10,
    height: 10,
    borderRadius: 5,
    borderWidth: 2,
  },
  banner: {
    minHeight: 44,
    flexDirection: "row",
    gap: 8,
    alignItems: "center",
    paddingHorizontal: 14,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
});
