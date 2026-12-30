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

const liveStatuses = new Set([
  "pending",
  "preparing",
  "writing_input",
  "requested",
  "executing",
  "running",
  "active",
  "started",
  "cancelling",
]);

export function workIsLive(work: Work): boolean {
  return [...work.tools, ...work.agents].some((item) =>
    liveStatuses.has(item.status.toLowerCase()),
  );
}

export function WorkActivityRow({
  work,
  onPress,
  selected = false,
}: {
  work: Work;
  onPress: () => void;
  selected?: boolean;
}) {
  const c = usePalette();
  const summary = [
    work.tools.length ? countLabel(work.tools.length, "tool", "tools") : null,
    work.agents.length ? countLabel(work.agents.length, "sub-agent", "sub-agents") : null,
  ]
    .filter(Boolean)
    .join(" · ");
  const items = [...work.tools, ...work.agents];
  const failed = items.some(({ status }) => ["failed", "denied"].includes(status.toLowerCase()));
  const state = failed
    ? "Failed"
    : workIsLive(work)
      ? "Running"
      : items.length && items.every(({ status }) => status.toLowerCase() === "completed")
        ? "Completed"
        : "";
  const tone = failed ? c.danger : selected ? c.ink : c.quiet;
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`View work${summary ? `, ${summary}` : ""}${state ? `, ${state}` : ""}`}
      accessibilityHint="Show work details"
      accessibilityState={{ expanded: selected }}
      onPress={onPress}
      style={({ pressed }) => [styles.trigger, { opacity: pressed ? 0.6 : 1 }]}
    >
      <NativeIcon name="ellipsis.bubble" size={16} color={tone} />
      <Text style={[styles.triggerText, { color: tone }]}>
        View work{state ? ` · ${state}` : ""}
        {summary ? ` · ${summary}` : ""}
      </Text>
      <NativeIcon name={selected ? "chevron.down" : "chevron.right"} size={13} color={tone} />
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

export function WorkActivityDetails({
  work,
  onClose,
  embedded = false,
}: {
  work: Work;
  onClose: () => void;
  embedded?: boolean;
}) {
  const c = usePalette();
  return (
    <View style={[styles.details, { backgroundColor: c.surface }]}>
      {!embedded ? (
        <View style={[styles.header, { borderColor: c.border }]}>
          <Text accessibilityRole="header" style={[styles.heading, { color: c.ink }]}>
            Work activity
          </Text>
          <NativeIconButton name="xmark" label="Close work activity" onPress={onClose} />
        </View>
      ) : null}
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
