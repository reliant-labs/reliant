import { navigation } from "@reliantlabs/app-core/navigation";
import { isChatActive } from "@reliantlabs/app-core/chat-visibility";
import {
  chatGroupOf,
  groupChatListed,
  type GroupSectionScope,
  type SectionGroup,
} from "@reliantlabs/app-core/project-group-chats";
import type { SFSymbol } from "expo-symbols";
import { useRef, type ComponentRef, type ReactNode } from "react";
import { findNodeHandle, Pressable, ScrollView, StyleSheet, Text, View } from "react-native";
import { ChatActivity, type Chat } from "../gen/reliant/v1/chat_pb";
import type { WorktreeSummary } from "../gen/reliant/v1/worktree_pb";
import { activityLabel, chatRecency } from "../lib/agent-history";
import { useLargeText } from "../lib/large-text";
import { navigationIcons } from "../lib/navigation-icons";
import { sidebarGroups } from "../lib/sidebar-grouping";
import { usePalette } from "../lib/theme";
import { DEFAULT_SIDEBAR_VIEW } from "../lib/sidebar-view";
import { ArchivedChats } from "./archived-chats";
import { ChatListOptions, type SidebarViewControls } from "./chat-list-options";
import { NativeIcon, NativeIconButton } from "./native-icon";
import type { RecentMachineMenu } from "./recent-machine-filter";

/** Open a chat's menu, beside the row it was asked from. */
export type ChatMenuHandler = (chat: Chat, anchor?: number) => void;

const ALL_PROJECTS: GroupSectionScope = { mode: "all" };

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
  onRetry?: () => void;
  projectNames?: ReadonlyMap<string, string>;
  machineMenu?: RecentMachineMenu;
  /** The list's filter, order and folded sections; absent, it shows everything. */
  controls?: SidebarViewControls;
  /** The project groups the person sees; undefined while loading. */
  groups?: readonly SectionGroup[];
  scope?: GroupSectionScope;
  /** The projects the list is narrowed to, if it is. */
  scopeProjectIds?: readonly string[];
  pinned?: ReadonlySet<string>;
  orgId?: string;
  onMenu?: ChatMenuHandler;
};

export function ChatRow({
  chat,
  selected,
  open,
  projectName,
  onMenu,
}: {
  chat: Chat;
  selected?: boolean;
  open: (chat: Chat) => void;
  projectName?: string;
  /** Holding the row asks for its menu. A chat shared with the person has none. */
  onMenu?: ChatMenuHandler;
}) {
  const anchor = useRef<ComponentRef<typeof View>>(null);
  const c = usePalette();
  const largeText = useLargeText();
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
  const hasMenu = !!onMenu && !chat.viewerAccess;
  const showMenu = () => onMenu?.(chat, findNodeHandle(anchor.current) ?? undefined);
  return (
    <Pressable
      ref={anchor}
      accessibilityRole="button"
      accessibilityState={{ selected: !!selected }}
      // A screen reader offers the held menu by name.
      accessibilityActions={hasMenu ? [{ name: "menu", label: "Chat actions" }] : undefined}
      onAccessibilityAction={hasMenu ? showMenu : undefined}
      onPress={() => open(chat)}
      onLongPress={hasMenu ? showMenu : undefined}
      style={({ pressed }) => [
        styles.chatRow,
        largeText && styles.chatRowStacked,
        (selected || pressed) && { backgroundColor: selected ? c.selected : c.surface },
      ]}
    >
      <View style={largeText ? styles.chatBodyStacked : styles.chatBody}>
        <Text numberOfLines={2} style={[styles.chatTitle, { color: c.ink }]}>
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

/**
 * A heading that folds the chats under it. Folded, it says how many there are
 * and whether one is waiting on the person, as web's does.
 */
function Section({
  title,
  icon,
  nested,
  chats,
  folded,
  onToggle,
  children,
}: {
  title: string;
  icon?: SFSymbol;
  nested?: boolean;
  chats: readonly Chat[];
  folded: boolean;
  /** Absent where nothing keeps the fold. */
  onToggle?: () => void;
  children: ReactNode;
}) {
  const c = usePalette();
  const needsYou = chats.some((chat) => chat.activity === ChatActivity.AWAITING_INPUT);
  return (
    <View>
      <Pressable
        accessibilityRole={onToggle ? "button" : "header"}
        accessibilityLabel={[
          title,
          folded ? `${chats.length} ${chats.length === 1 ? "chat" : "chats"}` : "",
          folded && needsYou ? "a chat needs you" : "",
        ]
          .filter(Boolean)
          .join(", ")}
        accessibilityState={onToggle ? { expanded: !folded } : undefined}
        disabled={!onToggle}
        onPress={onToggle}
        style={({ pressed }) => [styles.heading, pressed && { backgroundColor: c.surface }]}
      >
        {onToggle ? (
          <View style={styles.chevron}>
            <NativeIcon
              name={folded ? "chevron.right" : "chevron.down"}
              color={c.quiet}
              size={11}
            />
          </View>
        ) : null}
        {icon ? <NativeIcon name={icon} color={c.quiet} size={13} /> : null}
        <Text
          numberOfLines={1}
          style={[nested ? styles.nestedTitle : styles.title, { color: nested ? c.quiet : c.ink }]}
        >
          {title}
        </Text>
        {folded && needsYou ? (
          <View style={[styles.needsYou, { backgroundColor: c.attention }]} />
        ) : null}
        {folded ? <Text style={[styles.count, { color: c.quiet }]}>{chats.length}</Text> : null}
      </Pressable>
      {folded ? null : children}
    </View>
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
  onRetry,
  projectNames,
  machineMenu,
  controls,
  groups,
  scope = ALL_PROJECTS,
  scopeProjectIds,
  pinned,
  orgId,
  onMenu,
}: WorkspaceSidebarProps) {
  const c = usePalette();
  const { show, sort, folded } = controls?.view ?? DEFAULT_SIDEBAR_VIEW;
  const activeOnly = show === "active";
  // The open chat stays: opening an unread one marks it read, which must not
  // take it out from under the person.
  const shown = activeOnly
    ? chats.filter((chat) => chat.id === selected || isChatActive(chat.activity, chat.unread))
    : chats;
  const { generalChats, groupSections, projects } = sidebarGroups(shown, mainWorktrees, {
    sortOrder: sort,
    groups,
    scope,
    pinned,
  });
  const fold = (key: string) => ({
    folded: folded.includes(key),
    onToggle: controls ? () => controls.toggleFolded(key) : undefined,
  });
  const row = (chat: Chat) => (
    <ChatRow
      key={chat.id}
      chat={chat}
      selected={chat.id === selected}
      open={open}
      onMenu={onMenu}
    />
  );
  const archivedHere = (chat: Chat) => {
    const group = chatGroupOf(chat, groups);
    if (group) return groupChatListed(chat, group, scope);
    if (scope.mode === "all") return true;
    return !chat.generalChat && !!scopeProjectIds?.includes(chat.projectId);
  };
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
        <View style={controls ? styles.sectionRow : undefined}>
          <Text
            accessibilityRole="header"
            style={[styles.section, !controls && styles.sectionStandalone, { color: c.quiet }]}
          >
            {show === "archived"
              ? `Archived ${navigation.chats.label.toLowerCase()}`
              : `Recent ${navigation.chats.label.toLowerCase()}`}
          </Text>
          {controls ? <ChatListOptions controls={controls} machineMenu={machineMenu} /> : null}
        </View>
        {show === "archived" ? (
          <ArchivedChats
            orgId={orgId}
            listed={archivedHere}
            projectNames={projectNames}
            selected={selected}
            open={open}
            onMenu={onMenu}
          />
        ) : (
          <>
            {loading ? (
              <Text style={[styles.message, { color: c.quiet }]}>Loading chats…</Text>
            ) : null}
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
            {!loading && !failed && shown.length === 0 ? (
              <Text style={[styles.message, { color: c.quiet }]}>
                {machineMenu?.filter
                  ? "No recent chats match this filter"
                  : activeOnly
                    ? "No active chats"
                    : "No recent chats"}
              </Text>
            ) : null}
            {generalChats.length ? (
              <Section title="No project" chats={generalChats} {...fold("general")}>
                {generalChats.map(row)}
              </Section>
            ) : null}
            {groupSections.map((section) => (
              <Section
                key={section.groupId}
                title={section.groupName}
                icon="folder"
                chats={section.chats}
                {...fold(`group:${section.groupId}`)}
              >
                {section.chats.map(row)}
              </Section>
            ))}
            {projects.map((project) => (
              <Section
                key={project.id}
                title={projectNames?.get(project.id) ?? "Project"}
                chats={project.chats}
                {...fold(`project:${project.id}`)}
              >
                {project.workspaces
                  // A main workspace is listed with no chats, but not as an active one.
                  .filter((workspace) => !activeOnly || workspace.chats.length)
                  .map((workspace) => {
                    const rows = workspace.chats.length ? (
                      workspace.chats.map(row)
                    ) : (
                      <Text style={[styles.message, { color: c.quiet }]}>
                        {machineMenu?.filter ? "No chats shown" : "No chats yet"}
                      </Text>
                    );
                    return workspace.labelled ? (
                      <Section
                        key={workspace.worktreeId}
                        nested
                        title={workspace.worktreeName}
                        icon="arrow.triangle.branch"
                        chats={workspace.chats}
                        {...fold(workspace.worktreeId)}
                      >
                        {rows}
                      </Section>
                    ) : (
                      <View key={workspace.worktreeId}>{rows}</View>
                    );
                  })}
              </Section>
            ))}
          </>
        )}
      </ScrollView>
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
  // At large text sizes the time goes under the title, not into its width.
  chatRowStacked: { flexDirection: "column", gap: 3 },
  chatBody: { flex: 1, minWidth: 0, gap: 3 },
  chatBodyStacked: { alignSelf: "stretch", gap: 3 },
  chatTitle: { fontSize: 15, lineHeight: 21, fontWeight: "500" },
  caption: { fontSize: 13 },
  unread: { fontWeight: "600" },
  heading: {
    minHeight: 44,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    paddingHorizontal: 12,
    borderRadius: 10,
  },
  chevron: { width: 12, alignItems: "center" },
  title: { flex: 1, fontSize: 15, fontWeight: "600" },
  nestedTitle: { flex: 1, fontSize: 13 },
  needsYou: { width: 8, height: 8, borderRadius: 4 },
  count: { fontSize: 13, fontVariant: ["tabular-nums"] },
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
  message: { paddingHorizontal: 12, paddingVertical: 10 },
  retry: { minHeight: 44, justifyContent: "center" },
});
