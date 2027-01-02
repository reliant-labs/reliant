import { useState } from "react";
import {
  ActivityIndicator,
  Linking,
  Platform,
  Pressable,
  Share,
  StyleSheet,
  Text,
  View,
} from "react-native";
import type { SFSymbol } from "expo-symbols";

import {
  ChatActivity,
  ChatState,
  WorkflowState,
  WorkflowStopReason,
  type Chat,
} from "../gen/reliant/v1/chat_pb";
import { activityLabel } from "../lib/agent-history";
import { chatWebUrl } from "../lib/chat-action-link";
import { webBaseUrl } from "../lib/chat-web-origin";
import type { openConversation } from "../lib/chats";
import { useLargeText } from "../lib/large-text";
import { runControl } from "../lib/run-controls";
import { usePalette } from "../lib/theme";
import type { OpenAgentThread } from "../lib/use-agent-threads";
import type { MenuItem } from "./action-menu";
import { AgentRuns } from "./agent-runs";
import { ChatRenameForm } from "./chat-rename-form";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon, NativeIconButton } from "./native-icon";

function workflowStatus(state: WorkflowState, reason: WorkflowStopReason): string | undefined {
  if (state === WorkflowState.ACTIVE) return "Running";
  if (state === WorkflowState.PENDING) return "Starting";
  if (state !== WorkflowState.STOPPED) return undefined;
  if (reason === WorkflowStopReason.COMPLETED) return "Completed";
  if (reason === WorkflowStopReason.FAILED) return "Failed";
  if (reason === WorkflowStopReason.PAUSED) return "Paused";
  return "Stopped";
}

function startedAgo(createdAt?: string): string | undefined {
  if (!createdAt) return undefined;
  const elapsed = Date.now() - Date.parse(createdAt);
  if (!Number.isFinite(elapsed) || elapsed < 0) return undefined;
  const minutes = Math.floor(elapsed / 60000);
  if (minutes < 1) return "started just now";
  const [count, unit] =
    minutes < 60
      ? [minutes, "minute"]
      : minutes < 1440
        ? [Math.floor(minutes / 60), "hour"]
        : [Math.floor(minutes / 1440), "day"];
  return `started ${count} ${unit}${count === 1 ? "" : "s"} ago`;
}

/** A pane-local header, below UIKit's reserved toolbar and status region. */
export function ChatHeader({
  chat,
  title,
  projectName,
  onToggleSidebar,
  sidebarVisible,
  readOnly,
  onRenamed,
  manage,
  contextUsage,
  onCompact,
  session,
  onOpenThread,
  trailingClearance = 0,
}: {
  chat: Chat;
  title: string;
  projectName?: string;
  onToggleSidebar?: () => void;
  sidebarVisible?: boolean;
  readOnly?: boolean;
  onRenamed?: (chat: Chat) => void;
  /** What the owner can do to the chat: share, export and archive, or restore and delete. */
  manage?: readonly MenuItem[];
  contextUsage?: { used: number; limit: number } | null;
  /** Offered to the owner beside the context figure, once there is context to compact. */
  onCompact?: () => void;
  session?: ReturnType<typeof openConversation>;
  onOpenThread?: OpenAgentThread;
  trailingClearance?: number;
}) {
  const c = usePalette();
  const largeText = useLargeText();
  const [panel, setPanel] = useState<"details" | "rename" | "agents">();
  const [afterDismiss, setAfterDismiss] = useState<{ run: () => void }>();
  const [error, setError] = useState("");
  const url = chatWebUrl(webBaseUrl, chat.id);
  const workflowName = chat.selection?.workflowName || chat.workflowName;
  const status = workflowStatus(chat.workflowState, chat.workflowStopReason);
  const running =
    chat.workflowState === WorkflowState.ACTIVE || chat.workflowState === WorkflowState.PENDING;
  const headerStatus = activityLabel[chat.activity] ?? status;
  const headerContext = [
    headerStatus,
    workflowName || projectName,
    chat.noMachine ? "No machine" : undefined,
  ]
    .filter(Boolean)
    .join(" · ");
  const summary = [workflowName, startedAgo(chat.createdAt)].filter(Boolean).join(" · ");
  const owner = !readOnly && !chat.viewerAccess;
  const canRename = owner && !!onRenamed && chat.state !== ChatState.ARCHIVED;
  const close = () => {
    setPanel(undefined);
    setError("");
  };
  const open = () => {
    setError("");
    setPanel("details");
  };
  const formatTokens = (value: number) =>
    value >= 1000 ? `${(value / 1000).toFixed(1)}k` : String(value);
  const contextDetail =
    contextUsage && contextUsage.used > 0 && contextUsage.limit > 0
      ? `${formatTokens(contextUsage.used)} / ${formatTokens(contextUsage.limit)} · ${Math.round(Math.min(contextUsage.used / contextUsage.limit, 1) * 100)}%`
      : contextUsage && contextUsage.used === 0
        ? "No context used yet"
        : undefined;
  // The sheet goes first: what follows can ask a question or leave the chat.
  const choose = (action: () => void) => {
    close();
    if (Platform.OS === "ios") setAfterDismiss({ run: action });
    else action();
  };
  function row(
    icon: SFSymbol,
    label: string,
    action: () => void,
    { detail, danger }: { detail?: string; danger?: boolean } = {},
  ) {
    return (
      <Pressable
        key={label}
        accessibilityRole="button"
        accessibilityLabel={label}
        style={[styles.menuItem, { borderColor: c.border }]}
        onPress={action}
      >
        <NativeIcon name={icon} size={18} color={danger ? c.danger : c.quiet} />
        <View style={styles.rowText}>
          <Text style={[styles.rowLabel, { color: danger ? c.danger : c.ink }]}>{label}</Text>
          {detail ? <Text style={[styles.detail, { color: c.quiet }]}>{detail}</Text> : null}
        </View>
      </Pressable>
    );
  }
  return (
    <View style={[styles.container, { borderColor: c.border, backgroundColor: c.background }]}>
      <View
        style={[styles.row, trailingClearance ? { paddingRight: 14 + trailingClearance } : null]}
      >
        {onToggleSidebar ? (
          <NativeIconButton
            name="sidebar.leading"
            label={sidebarVisible ? "Hide sidebar" : "Show sidebar"}
            expanded={sidebarVisible}
            onPress={onToggleSidebar}
          />
        ) : null}
        <Pressable
          accessibilityRole="button"
          accessibilityLabel="Chat details"
          accessibilityState={{ expanded: panel === "details" }}
          onPress={open}
          style={styles.titleButton}
        >
          <View style={styles.heading}>
            <View style={styles.titleLine}>
              <Text
                numberOfLines={largeText ? 2 : 1}
                accessibilityRole="header"
                style={[styles.title, { color: c.ink }]}
              >
                {title}
              </Text>
              <NativeIcon name="chevron.down" size={13} color={c.quiet} />
            </View>
            {headerContext ? (
              <View style={styles.statusLine}>
                {chat.activity === ChatActivity.RUNNING ? (
                  <ActivityIndicator size="small" color={c.action} style={styles.statusIcon} />
                ) : null}
                <Text numberOfLines={1} style={[styles.subtitle, { color: c.quiet }]}>
                  {headerContext}
                </Text>
              </View>
            ) : null}
          </View>
        </Pressable>
      </View>
      <ChatSheet
        visible={!!panel}
        onClose={close}
        closeLabel={panel === "rename" ? "Cancel" : "Done"}
        onBack={panel === "rename" || panel === "agents" ? open : undefined}
        onDismiss={() => {
          setAfterDismiss(undefined);
          afterDismiss?.run();
        }}
        title={panel === "rename" ? "Rename chat" : panel === "agents" ? "Agent runs" : title}
      >
        {panel === "details" ? (
          <>
            {summary ? <Text style={[styles.summary, { color: c.quiet }]}>{summary}</Text> : null}
            {canRename ? row("pencil", "Rename chat", () => setPanel("rename")) : null}
            {workflowName || contextDetail ? (
              <View style={[styles.group, { borderColor: c.border }]}>
                {workflowName ? (
                  <View style={[styles.menuItem, { borderColor: c.border }]}>
                    <NativeIcon
                      name="point.3.connected.trianglepath.dotted"
                      size={18}
                      color={c.quiet}
                    />
                    <View style={styles.rowText}>
                      <Text style={[styles.rowLabel, { color: c.ink }]}>
                        Workflow: {workflowName}
                      </Text>
                      {status ? (
                        <Text style={[styles.detail, { color: c.quiet }]}>{status}</Text>
                      ) : null}
                    </View>
                    {running ? <ActivityIndicator size="small" color={c.action} /> : null}
                  </View>
                ) : null}
                {contextDetail ? (
                  <View style={[styles.menuItem, { borderColor: c.border }]}>
                    <NativeIcon name="chart.pie" size={18} color={c.quiet} />
                    <View style={styles.rowText}>
                      <Text style={[styles.rowLabel, { color: c.ink }]}>Context</Text>
                      <Text style={[styles.detail, { color: c.quiet }]}>{contextDetail}</Text>
                    </View>
                  </View>
                ) : null}
                {owner && onCompact && contextDetail && contextUsage?.used
                  ? row(
                      "arrow.down.right.and.arrow.up.left",
                      "Compact context",
                      () => choose(onCompact),
                      {
                        detail:
                          "The agent continues from a summary of the conversation so far, which frees up context. Your messages stay in the chat.",
                      },
                    )
                  : null}
              </View>
            ) : null}
            {session && onOpenThread && owner
              ? row("person.2", "Agent runs", () => setPanel("agents"))
              : null}
            <View style={[styles.group, { borderColor: c.border }]}>
              {row("doc.on.doc", "Share chat ID", () => {
                void Share.share({ message: chat.id }).catch(() =>
                  setError("Could not share the chat ID."),
                );
              })}
              {url
                ? row("square.and.arrow.up", "Share chat link", () => {
                    void Share.share({ message: url }).catch(() =>
                      setError("Could not share the chat link."),
                    );
                  })
                : null}
              {url
                ? row("safari", "Open chat in browser", () => {
                    void Linking.openURL(url).catch(() => setError("Could not open the browser."));
                  })
                : null}
            </View>
            {owner && manage?.length ? (
              <View style={[styles.group, { borderColor: c.border }]}>
                {manage.map(({ icon, label, danger, onPress }) =>
                  row(icon, label, () => choose(onPress), { danger }),
                )}
              </View>
            ) : null}
          </>
        ) : null}
        {panel === "agents" && session && onOpenThread && owner ? (
          <AgentRuns
            session={session}
            runPaused={runControl(chat) === "resume"}
            onOpen={(...agent) => choose(() => onOpenThread(...agent))}
          />
        ) : null}
        {panel === "rename" ? (
          <ChatRenameForm
            chat={chat}
            title={title}
            onRenamed={(renamed) => onRenamed?.(renamed)}
            onDone={() => setPanel("details")}
          />
        ) : null}
        {error ? (
          <Text accessibilityRole="alert" style={{ color: c.danger }}>
            {error}
          </Text>
        ) : null}
      </ChatSheet>
    </View>
  );
}

const styles = StyleSheet.create({
  container: { borderBottomWidth: StyleSheet.hairlineWidth },
  row: { minHeight: 60, flexDirection: "row", alignItems: "center", paddingHorizontal: 14, gap: 8 },
  titleButton: {
    flex: 1,
    minWidth: 0,
    minHeight: 52,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
  },
  heading: { flexShrink: 1, minWidth: 0 },
  titleLine: { flexDirection: "row", alignItems: "center", gap: 6 },
  title: { fontSize: 17, fontWeight: "600", flexShrink: 1 },
  statusLine: { flexDirection: "row", alignItems: "center", gap: 3, marginTop: 2 },
  statusIcon: { transform: [{ scale: 0.65 }], width: 15 },
  subtitle: { fontSize: 12, flexShrink: 1 },
  summary: { fontSize: 13, marginBottom: 8 },
  group: {
    borderWidth: StyleSheet.hairlineWidth,
    borderRadius: 12,
    overflow: "hidden",
    marginBottom: 12,
  },
  menuItem: {
    minHeight: 52,
    flexDirection: "row",
    alignItems: "center",
    gap: 12,
    paddingHorizontal: 14,
    paddingVertical: 8,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  rowText: { flex: 1, minWidth: 0 },
  rowLabel: { fontSize: 15, fontWeight: "500" },
  detail: { fontSize: 12, marginTop: 2 },
});
