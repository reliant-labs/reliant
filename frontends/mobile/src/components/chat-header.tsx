import { useState } from "react";
import { Linking, Pressable, StyleSheet, Text, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { chatWebUrl } from "../lib/chat-action-link";
import { usePalette } from "../lib/theme";
import { NativeIcon, NativeIconButton } from "./native-icon";

// forge:lint-disable-next-line forgeconv-frontend-process-env: The trusted browser origin is fixed for this native build's environment.
const webBaseUrl = process.env.EXPO_PUBLIC_RELIANT_WEB_URL;

/** A pane-local header: no title or controls occupy UIKit's reserved status region. */
export function ChatHeader({
  chat,
  title,
  projectName,
  onToggleSidebar,
  sidebarVisible,
}: {
  chat: Chat;
  title: string;
  projectName?: string;
  onToggleSidebar?: () => void;
  sidebarVisible?: boolean;
}) {
  const c = usePalette();
  const [panel, setPanel] = useState<"details" | "menu">();
  const [linkError, setLinkError] = useState(false);
  const url = chatWebUrl(webBaseUrl, chat.id);
  const details = [
    projectName && ["Project", projectName],
    chat.worktree?.name && ["Checkout", chat.worktree.name],
    (chat.selection?.workflowName || chat.workflowName) && [
      "Workflow",
      chat.selection?.workflowName || chat.workflowName,
    ],
    chat.runId && ["Run", chat.runId],
  ].filter((item): item is string[] => !!item);
  return (
    <View style={[styles.container, { borderColor: c.border, backgroundColor: c.background }]}>
      <View style={styles.row}>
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
          onPress={() => setPanel(panel === "details" ? undefined : "details")}
          style={styles.titleButton}
        >
          <View style={styles.heading}>
            <Text
              numberOfLines={1}
              accessibilityRole="header"
              style={[styles.title, { color: c.ink }]}
            >
              {title}
            </Text>
            {projectName ? (
              <Text numberOfLines={1} style={[styles.subtitle, { color: c.quiet }]}>
                {projectName}
              </Text>
            ) : null}
          </View>
          <NativeIcon name="chevron.down" size={13} color={c.quiet} />
        </Pressable>
        <NativeIconButton
          name="ellipsis"
          label="More options"
          expanded={panel === "menu"}
          onPress={() => setPanel(panel === "menu" ? undefined : "menu")}
        />
      </View>
      {panel === "details" ? (
        <View style={[styles.panel, { borderColor: c.border }]}>
          {details.length ? (
            details.map(([label, value]) => (
              <View key={label} style={styles.detail}>
                <Text style={[styles.label, { color: c.quiet }]}>{label}</Text>
                <Text selectable style={[styles.value, { color: c.ink }]}>
                  {value}
                </Text>
              </View>
            ))
          ) : (
            <Text style={{ color: c.quiet }}>No additional details available.</Text>
          )}
        </View>
      ) : null}
      {panel === "menu" ? (
        <View style={[styles.panel, { borderColor: c.border }]}>
          {url ? (
            <Pressable
              accessibilityRole="button"
              onPress={() => {
                setLinkError(false);
                void Linking.openURL(url).catch(() => setLinkError(true));
              }}
              style={styles.menuItem}
            >
              <Text style={{ color: c.action }}>Open chat in browser</Text>
            </Pressable>
          ) : (
            <Text style={{ color: c.quiet }}>More chat actions are available on the web.</Text>
          )}
          {linkError ? (
            <Text accessibilityRole="alert" style={{ color: c.danger }}>
              Could not open the browser.
            </Text>
          ) : null}
        </View>
      ) : null}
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
  title: { fontSize: 17, fontWeight: "600" },
  subtitle: { fontSize: 12, marginTop: 2 },
  panel: {
    borderTopWidth: StyleSheet.hairlineWidth,
    paddingHorizontal: 18,
    paddingVertical: 12,
    gap: 10,
  },
  detail: { flexDirection: "row", gap: 12 },
  label: { width: 72, fontSize: 13 },
  value: { flex: 1, fontSize: 13 },
  menuItem: { minHeight: 44, justifyContent: "center" },
});
