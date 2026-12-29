import { Pressable, ScrollView, StyleSheet, Text, View } from "react-native";

import { usePalette } from "../lib/theme";
import { NativeIcon, NativeIconButton } from "./native-icon";

// Structural so the conversation's work model can be shared without coupling the
// details view to message transport or presentation (sheet versus side panel).
type WorkItem = { id: string; name: string; status: string };
type Work = { id: string; tools: readonly WorkItem[]; agents: readonly WorkItem[] };

function countLabel(count: number, singular: string, plural: string) {
  return `${count} ${count === 1 ? singular : plural}`;
}

export function WorkActivityRow({ work, onPress }: { work: Work; onPress: () => void }) {
  const c = usePalette();
  const summary = [
    work.tools.length ? countLabel(work.tools.length, "tool", "tools") : null,
    work.agents.length ? countLabel(work.agents.length, "sub-agent", "sub-agents") : null,
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`View work${summary ? `, ${summary}` : ""}`}
      accessibilityHint="Show work details"
      onPress={onPress}
      style={({ pressed }) => [styles.trigger, { opacity: pressed ? 0.6 : 1 }]}
    >
      <NativeIcon name="ellipsis.bubble" size={16} color={c.quiet} />
      <Text style={[styles.triggerText, { color: c.quiet }]}>
        View work{summary ? ` · ${summary}` : ""}
      </Text>
      <NativeIcon name="chevron.right" size={13} color={c.quiet} />
    </Pressable>
  );
}

const statusLabels: Record<string, string> = {
  pending: "Queued",
  preparing: "Preparing",
  writing_input: "Preparing",
  requested: "Requested",
  executing: "Running",
  running: "Running",
  active: "Running",
  started: "Running",
  cancelling: "Stopping",
  backgrounded: "In background",
  completed: "Completed",
  denied: "Denied",
  failed: "Failed",
  cancelled: "Cancelled",
  paused: "Paused",
  unknown: "Status unavailable",
};

function WorkSection({ title, items }: { title: string; items: readonly WorkItem[] }) {
  const c = usePalette();
  return (
    <View style={styles.section}>
      <Text accessibilityRole="header" style={[styles.sectionTitle, { color: c.ink }]}>
        {title}
      </Text>
      {items.length === 0 ? (
        <Text style={[styles.empty, { color: c.quiet }]}>None</Text>
      ) : (
        items.map((item) => (
          <View key={item.id} style={[styles.item, { borderColor: c.border }]}>
            <Text style={[styles.itemName, { color: c.ink }]}>{item.name || "Unnamed"}</Text>
            <Text style={[styles.status, { color: c.quiet }]}>
              {statusLabels[item.status.toLowerCase()] ?? "Status unavailable"}
            </Text>
          </View>
        ))
      )}
    </View>
  );
}

export function WorkActivityDetails({ work, onClose }: { work: Work; onClose: () => void }) {
  const c = usePalette();
  return (
    <View style={[styles.details, { backgroundColor: c.surface }]}>
      <View style={[styles.header, { borderColor: c.border }]}>
        <Text accessibilityRole="header" style={[styles.heading, { color: c.ink }]}>
          Work activity
        </Text>
        <NativeIconButton name="xmark" label="Close work activity" onPress={onClose} />
      </View>
      <ScrollView contentContainerStyle={styles.content}>
        <WorkSection title="Tools" items={work.tools} />
        <WorkSection title="Sub-agents" items={work.agents} />
      </ScrollView>
    </View>
  );
}

const styles = StyleSheet.create({
  trigger: {
    minHeight: 44,
    flexDirection: "row",
    alignItems: "center",
    gap: 7,
    alignSelf: "flex-start",
    maxWidth: "100%",
  },
  triggerText: { fontSize: 14, flexShrink: 1 },
  details: { flex: 1 },
  header: {
    minHeight: 52,
    paddingLeft: 16,
    paddingRight: 8,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "space-between",
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  heading: { fontSize: 18, fontWeight: "600", flexShrink: 1 },
  content: { paddingHorizontal: 16, paddingVertical: 16, gap: 24, paddingBottom: 32 },
  section: { gap: 8 },
  sectionTitle: { fontSize: 16, fontWeight: "600" },
  empty: { fontSize: 14 },
  item: {
    minHeight: 44,
    paddingVertical: 8,
    borderBottomWidth: StyleSheet.hairlineWidth,
    justifyContent: "center",
    gap: 3,
  },
  itemName: { fontSize: 15, fontWeight: "500" },
  status: { fontSize: 13 },
});
