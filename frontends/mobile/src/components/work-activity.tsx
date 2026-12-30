import { useEffect, useState } from "react";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";
import type { TurnWork } from "../lib/turn-work";

import { usePalette } from "../lib/theme";
import { NativeIcon } from "./native-icon";

type WorkItem = TurnWork["tools"][number];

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

export function workIsLive(work: TurnWork): boolean {
  return [...work.tools, ...work.agents].some((item) =>
    liveStatuses.has(item.status.toLowerCase()),
  );
}

type Category = "read" | "searched" | "web" | "ran" | "edited" | "planned" | "spawned" | "other";

function category(name: string): Category {
  const n = name.toLowerCase();
  if (n === "websearch" || n === "fetch") return "web";
  if (n.includes("/") || n.startsWith("mcp_")) return "other";
  if (n === "agent" || n.includes("spawn") || n.includes("subagent") || n.includes("sub_agent"))
    return "spawned";
  if (["view", "read", "read_files"].includes(n)) return "read";
  if (["write", "edit", "patch", "find_replace", "move_code"].includes(n)) return "edited";
  if (["grep", "glob", "ls", "find_files", "diagnostics"].includes(n)) return "searched";
  if (
    [
      "shell",
      "shell_list",
      "shell_output",
      "shell_wait",
      "wait_for_machine",
      "shell_kill",
      "run_command",
      "worktree",
    ].includes(n)
  )
    return "ran";
  if (
    ["create_plan", "update_plan", "get_plan", "update_task", "add_task", "list_tasks"].includes(n)
  )
    return "planned";
  return "other";
}

const phrases: Record<Category, [string, string]> = {
  read: ["file read", "files read"],
  searched: ["search", "searches"],
  web: ["web lookup", "web lookups"],
  ran: ["command", "commands"],
  edited: ["file edited", "files edited"],
  planned: ["plan update", "plan updates"],
  spawned: ["sub-agent action", "sub-agent actions"],
  other: ["other tool", "other tools"],
};
const liveVerbs: Record<Category, string> = {
  read: "Reading",
  searched: "Searching",
  web: "Looking up the web",
  ran: "Running a command",
  edited: "Editing",
  planned: "Planning",
  spawned: "Coordinating agents",
  other: "Working",
};

function summary(work: TurnWork, live: boolean) {
  const counts = new Map<Category, number>();
  for (const tool of work.tools) {
    const key = category(tool.name);
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  const countText = (Object.keys(phrases) as Category[])
    .filter((key) => counts.has(key))
    .map((key) => countLabel(counts.get(key)!, ...phrases[key]))
    .join(" · ");
  const failed = work.tools.filter((item) =>
    ["failed", "denied"].includes(item.status.toLowerCase()),
  ).length;
  const current =
    [...work.tools].reverse().find((item) => liveStatuses.has(item.status.toLowerCase())) ??
    work.tools[work.tools.length - 1];
  const runningAgents = work.agents.filter((item) =>
    liveStatuses.has(item.status.toLowerCase()),
  ).length;
  const headline = !live
    ? "Activity"
    : runningAgents
      ? `Coordinating ${countLabel(runningAgents, "agent", "agents")}`
      : current
        ? liveVerbs[category(current.name)]
        : "Thinking";
  return {
    headline,
    countText,
    failed: failed ? countLabel(failed, "failed step", "failed steps") : "",
  };
}

function elapsed(work: TurnWork, live: boolean, now: number): string | undefined {
  const start = work.startedAt ? Date.parse(work.startedAt) : NaN;
  const end = live ? now : work.completedAt ? Date.parse(work.completedAt) : NaN;
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return undefined;
  const seconds = Math.floor((end - start) / 1000);
  const minutes = Math.floor(seconds / 60);
  const pad = (n: number) => String(n).padStart(2, "0");
  return minutes < 60
    ? `${minutes}:${pad(seconds % 60)}`
    : `${Math.floor(minutes / 60)}:${pad(minutes % 60)}:${pad(seconds % 60)}`;
}

export function WorkActivityRow({
  work,
  onPress,
  selected = false,
  isLive,
}: {
  work: TurnWork;
  onPress: () => void;
  selected?: boolean;
  isLive?: boolean;
}) {
  const c = usePalette();
  const live = isLive ?? workIsLive(work);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!live || !work.startedAt) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [live, work.startedAt]);
  const { headline, countText, failed } = summary(work, live);
  const duration = elapsed(work, live, now);
  const tone = c.quiet;
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={[headline, countText, failed, duration ? `elapsed ${duration}` : ""]
        .filter(Boolean)
        .join(", ")}
      accessibilityHint={selected ? "Hide activity details" : "Show activity details"}
      accessibilityState={{ expanded: selected }}
      onPress={onPress}
      style={({ pressed }) => [styles.trigger, { opacity: pressed ? 0.6 : 1 }]}
    >
      {live ? (
        <ActivityIndicator size="small" color={c.action} />
      ) : (
        <NativeIcon name="list.bullet" size={16} color={tone} />
      )}
      <Text numberOfLines={1} style={[styles.triggerText, { color: tone }]}>
        {headline}
        {countText ? ` · ${countText}` : ""}
        {failed ? ` · ${failed}` : ""}
      </Text>
      {duration ? <Text style={[styles.status, { color: tone }]}>{duration}</Text> : null}
      <NativeIcon name={selected ? "chevron.down" : "chevron.right"} size={13} color={tone} />
    </Pressable>
  );
}

export function WorkActivityFold({ work, isLive }: { work: TurnWork; isLive?: boolean }) {
  const [expanded, setExpanded] = useState(false);
  return (
    <View>
      <WorkActivityRow
        work={work}
        selected={expanded}
        isLive={isLive}
        onPress={() => setExpanded((value) => !value)}
      />
      {expanded ? <WorkActivityInlineDetails work={work} /> : null}
    </View>
  );
}

function WorkActivityInlineDetails({ work }: { work: TurnWork }) {
  return (
    <View style={styles.inlineContent}>
      {work.tools.length ? <WorkSection title="Tools" items={work.tools} /> : null}
      {work.agents.length ? <WorkSection title="Sub-agents" items={work.agents} /> : null}
    </View>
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

  inlineContent: { paddingLeft: 24, paddingBottom: 12, gap: 12 },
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
  status: { fontSize: 13, fontVariant: ["tabular-nums"] },
});
