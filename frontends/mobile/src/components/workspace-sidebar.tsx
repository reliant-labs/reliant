import { navigation } from "@reliantlabs/app-core/navigation";
import type { SFSymbol } from "expo-symbols";
import { Pressable, ScrollView, StyleSheet, Text, View } from "react-native";
import { ChatActivity, type Chat } from "../gen/reliant/v1/chat_pb";
import type { WorktreeSummary } from "../gen/reliant/v1/worktree_pb";
import { activityLabel, chatRecency } from "../lib/agent-history";
import { navigationIcons } from "../lib/navigation-icons";
import { sidebarGroups } from "../lib/sidebar-grouping";
import { usePalette } from "../lib/theme";
import { NativeIcon, NativeIconButton } from "./native-icon";
import { RecentMachineFilter, type RecentMachineMenu } from "./recent-machine-filter";

export type WorkspaceSidebarProps = {
  chats: Chat[];
  mainWorktrees?: readonly WorktreeSummary[];
  selected?: string;
  loading?: boolean;
  failed?: boolean;
  open: (chat: Chat) => void;
  onSearch?: () => void;
  onNew?: () => void;
  onNewWorkspace?: () => void;
  onClose?: () => void;
  onProjects?: () => void;
  projectName?: string;
  onInbox?: () => void;
  unreadCount?: number;
  onRuns?: () => void;
  onSettings?: () => void;
  onRetry?: () => void;
  projectNames?: ReadonlyMap<string, string>;
  machineMenu?: RecentMachineMenu;
};

export function ChatRow({
  chat,
  selected,
  open,
  projectName,
  titleLines,
}: {
  chat: Chat;
  selected?: boolean;
  open: (chat: Chat) => void;
  projectName?: string;
  /** Cuts a long title off after this many lines. Unset shows it whole. */
  titleLines?: number;
}) {
  const c = usePalette();
  const status = activityLabel[chat.activity];
  const time = chatRecency(chat.lastActive || chat.updatedAt);
  const tone =
    chat.activity === ChatActivity.RUNNING
      ? c.success
      : chat.activity === ChatActivity.ERROR
        ? c.danger
        : chat.activity === ChatActivity.AWAITING_INPUT
          ? c.attention
          : c.quiet;
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityState={{ selected: !!selected }}
      onPress={() => open(chat)}
      style={({ pressed }) => [
        styles.chatRow,
        (selected || pressed) && { backgroundColor: selected ? c.selected : c.surface },
      ]}
    >
      <View style={styles.chatBody}>
        <Text numberOfLines={titleLines} style={[styles.chatTitle, { color: c.ink }]}>
          {chat.title || "Untitled chat"}
        </Text>
        {projectName ? (
          <Text style={[styles.caption, { color: c.quiet }]}>{projectName}</Text>
        ) : null}
        {status ? <Text style={[styles.caption, { color: tone }]}>{status}</Text> : null}
        {/* Unread sorts a chat to the top, so the row says why it is there. */}
        {chat.unread && !status ? (
          <Text style={[styles.caption, styles.unread, { color: c.ink }]}>Unread</Text>
        ) : null}
      </View>
      {time ? <Text style={[styles.time, { color: c.quiet }]}>{time}</Text> : null}
    </Pressable>
  );
}

function NavRow({
  icon,
  label,
  detail,
  count,
  onPress,
}: {
  icon: SFSymbol;
  label: string;
  detail?: string;
  count?: number;
  onPress: () => void;
}) {
  const c = usePalette();
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={count && count > 0 ? `${label}, ${count} unread` : label}
      onPress={onPress}
      style={({ pressed }) => [styles.navRow, pressed && { backgroundColor: c.surface }]}
    >
      <NativeIcon name={icon} color={c.quiet} size={18} />
      <View style={styles.chatBody}>
        <Text
          style={[detail ? styles.caption : styles.navLabel, { color: detail ? c.quiet : c.ink }]}
        >
          {label}
        </Text>
        {detail ? <Text style={[styles.navLabel, { color: c.ink }]}>{detail}</Text> : null}
      </View>
      {count != null && count > 0 ? (
        <Text style={[styles.badge, { backgroundColor: c.action, color: c.onAction }]}>
          {count}
        </Text>
      ) : null}
      {detail ? <NativeIcon name="chevron.down" color={c.quiet} size={14} /> : null}
    </Pressable>
  );
}

export function WorkspaceSidebar({
  chats,
  mainWorktrees,
  selected,
  loading,
  failed,
  open,
  onSearch,
  onNew,
  onNewWorkspace,
  onClose,
  onProjects,
  projectName,
  onInbox,
  unreadCount,
  onRuns,
  onSettings,
  onRetry,
  projectNames,
  machineMenu,
}: WorkspaceSidebarProps) {
  const c = usePalette();
  const { generalChats, projects } = sidebarGroups(chats, mainWorktrees);
  return (
    <View style={styles.root}>
      {onSearch || onNew || onClose ? (
        <View style={styles.header}>
          {onClose ? (
            <NativeIconButton name="xmark" label="Close sidebar" onPress={onClose} size={17} />
          ) : null}
          <View style={styles.spacer} />
          {onSearch ? (
            <NativeIconButton
              name="magnifyingglass"
              label="Search chats"
              onPress={onSearch}
              size={17}
            />
          ) : null}
          {onNew ? (
            <NativeIconButton name="square.and.pencil" label="New chat" onPress={onNew} size={17} />
          ) : null}
        </View>
      ) : null}
      <ScrollView
        style={styles.scroll}
        contentContainerStyle={styles.scrollContent}
        keyboardShouldPersistTaps="handled"
      >
        {onProjects ? (
          <NavRow
            icon="folder"
            label="Projects"
            detail={projectName || "All projects"}
            onPress={onProjects}
          />
        ) : null}
        {onNewWorkspace ? (
          <NavRow icon="plus" label="New workspace" onPress={onNewWorkspace} />
        ) : null}
        {onInbox ? (
          <NavRow
            icon={navigationIcons[navigation.inbox.icon]}
            label={navigation.inbox.label}
            count={unreadCount}
            onPress={onInbox}
          />
        ) : null}
        {onRuns ? (
          <NavRow
            icon={navigationIcons[navigation.runs.icon]}
            label={navigation.runs.label}
            onPress={onRuns}
          />
        ) : null}
        <View style={machineMenu ? styles.sectionRow : undefined}>
          <Text
            accessibilityRole="header"
            style={[styles.section, !machineMenu && styles.sectionStandalone, { color: c.quiet }]}
          >
            {`Recent ${navigation.chats.label.toLowerCase()}`}
          </Text>
          {machineMenu ? <RecentMachineFilter menu={machineMenu} /> : null}
        </View>
        {loading ? <Text style={[styles.message, { color: c.quiet }]}>Loading chats…</Text> : null}
        {failed ? (
          <View style={styles.message}>
            <Text style={{ color: c.quiet }}>Chats unavailable</Text>
            {onRetry ? (
              <Pressable accessibilityRole="button" onPress={onRetry} style={styles.retry}>
                <Text style={{ color: c.action }}>Retry</Text>
              </Pressable>
            ) : null}
          </View>
        ) : null}
        {!loading && !failed && chats.length === 0 ? (
          <Text style={[styles.message, { color: c.quiet }]}>
            {machineMenu?.filter ? "No recent chats match this filter" : "No recent chats"}
          </Text>
        ) : null}
        {generalChats.map((chat) => (
          <ChatRow key={chat.id} chat={chat} selected={chat.id === selected} open={open} />
        ))}
        {projects.map((project) => (
          <View key={project.id}>
            <Text accessibilityRole="header" style={[styles.section, { color: c.quiet }]}>
              {projectNames?.get(project.id) ?? "Project"}
            </Text>
            {project.workspaces.map((workspace) => (
              <View key={workspace.worktreeId}>
                <Text
                  accessibilityRole="header"
                  style={[styles.caption, styles.workspaceLabel, { color: c.quiet }]}
                >
                  {workspace.worktreeName}
                </Text>
                {workspace.chats.length === 0 ? (
                  <Text style={[styles.message, { color: c.quiet }]}>
                    {machineMenu?.filter ? "No chats shown" : "No chats yet"}
                  </Text>
                ) : null}
                {workspace.chats.map((chat) => (
                  <ChatRow key={chat.id} chat={chat} selected={chat.id === selected} open={open} />
                ))}
              </View>
            ))}
          </View>
        ))}
      </ScrollView>
      {onSettings ? (
        <View style={[styles.footer, { borderColor: c.border }]}>
          <NavRow
            icon={navigationIcons[navigation.settings.icon]}
            label={navigation.settings.label}
            onPress={onSettings}
          />
        </View>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1, minHeight: 0 },
  header: { flexDirection: "row", alignItems: "center", paddingHorizontal: 12, minHeight: 56 },
  spacer: { flex: 1 },
  scroll: { flex: 1, minHeight: 0 },
  scrollContent: { paddingHorizontal: 10, paddingBottom: 20 },
  navRow: {
    flexDirection: "row",
    alignItems: "center",
    minHeight: 48,
    gap: 12,
    paddingHorizontal: 12,
    paddingVertical: 8,
    borderRadius: 10,
  },
  navLabel: { fontSize: 15, fontWeight: "600" },
  sectionRow: { flexDirection: "row", alignItems: "center", paddingTop: 10 },
  section: {
    flex: 1,
    fontSize: 13,
    fontWeight: "600",
    paddingHorizontal: 12,
  },
  sectionStandalone: { paddingTop: 20, paddingBottom: 6 },
  chatRow: {
    minHeight: 48,
    paddingVertical: 10,
    paddingHorizontal: 12,
    borderRadius: 10,
    flexDirection: "row",
    alignItems: "flex-start",
    gap: 8,
  },
  chatBody: { flex: 1, minWidth: 0, gap: 3 },
  chatTitle: { fontSize: 15, lineHeight: 21, fontWeight: "500" },
  caption: { fontSize: 13 },
  unread: { fontWeight: "600" },
  workspaceLabel: { paddingHorizontal: 12, paddingTop: 8, paddingBottom: 4 },
  time: { fontSize: 11, paddingTop: 3, fontVariant: ["tabular-nums"] },
  badge: {
    minWidth: 22,
    overflow: "hidden",
    textAlign: "center",
    paddingHorizontal: 6,
    paddingVertical: 3,
    borderRadius: 12,
    fontSize: 12,
    fontWeight: "700",
  },
  footer: { borderTopWidth: StyleSheet.hairlineWidth, paddingHorizontal: 10, paddingVertical: 6 },
  message: { paddingHorizontal: 12, paddingVertical: 10 },
  retry: { minHeight: 44, justifyContent: "center" },
});
