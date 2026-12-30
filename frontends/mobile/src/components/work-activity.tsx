import { useEffect, useState } from "react";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";
import type { TurnWork } from "../lib/turn-work";
import type { SFSymbol } from "expo-symbols";

import { usePalette } from "../lib/theme";
import { NativeIcon } from "./native-icon";
import { AgentMarkdown } from "./agent-markdown";
import { CodeBlock } from "./code-block";

// Formatting is specific to tool bodies, not Markdown fences. Bound parsing and
// stringify work for large results, which are still available unchanged.
function formatToolBody(content: string, truncated = false): string {
  if (truncated || content.length > 100_000 || !/^[\s]*[\[{]/.test(content)) return content;
  try {
    JSON.parse(content);
  } catch {
    return content;
  }
  // Only adjust whitespace. Parse/stringify would change large numeric IDs,
  // escapes, or duplicate keys in the original tool payload.
  const tokens = content.match(/"(?:[^"\\]|\\[\s\S])*"|[{}\[\],:]|[^\s{}\[\],:"]+/g) ?? [];
  let depth = 0;
  let formatted = "";
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i];
    if ((token === "{" && tokens[i + 1] === "}") || (token === "[" && tokens[i + 1] === "]")) {
      formatted += token + tokens[++i];
    } else if (token === "{" || token === "[") {
      if (++depth > 32) return content;
      formatted += `${token}\n${"  ".repeat(depth)}`;
    } else if (token === "}" || token === "]") {
      formatted += `\n${"  ".repeat(--depth)}${token}`;
    } else if (token === ",") {
      formatted += `,\n${"  ".repeat(depth)}`;
    } else {
      formatted += token === ":" ? ": " : token;
    }
    if (formatted.length > 100_000) return content;
  }
  return formatted;
}

type WorkItem = TurnWork["tools"][number];
export type FetchToolBodies = (
  ids: string[],
  options?: { signal?: AbortSignal },
) => Promise<{
  bodies: Record<
    string,
    { blockId: string; input?: string; content?: string; truncated?: boolean }
  >;
  notFound: string[];
}>;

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
  const countParts = (Object.keys(phrases) as Category[])
    .filter((key) => counts.has(key))
    .map((key) => countLabel(counts.get(key)!, ...phrases[key]));
  if (work.reports?.length)
    countParts.push(countLabel(work.reports.length, "agent message", "agent messages"));
  const countText = countParts.join(" · ");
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
        ? (current.label ?? liveVerbs[category(current.name)])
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

export function WorkActivityFold({
  work,
  isLive,
  fetchBodies,
  onInspect,
}: {
  work: TurnWork;
  isLive?: boolean;
  fetchBodies?: FetchToolBodies;
  onInspect?: () => void;
}) {
  const [expanded, setExpanded] = useState(false);
  return (
    <View>
      <WorkActivityRow
        work={work}
        selected={expanded}
        isLive={isLive}
        onPress={() => {
          onInspect?.();
          setExpanded((value) => !value);
        }}
      />
      {expanded ? (
        <WorkActivityInlineDetails work={work} fetchBodies={fetchBodies} onInspect={onInspect} />
      ) : null}
    </View>
  );
}

function WorkActivityInlineDetails({
  work,
  fetchBodies,
  onInspect,
}: {
  work: TurnWork;
  fetchBodies?: FetchToolBodies;
  onInspect?: () => void;
}) {
  const c = usePalette();
  return (
    <View style={[styles.inlineContent, { borderLeftColor: c.border }]}>
      <WorkSection
        items={work.tools}
        reports={work.reports}
        fetchBodies={fetchBodies}
        onInspect={onInspect}
      />
      {work.agents.length ? <WorkSection items={work.agents} agent /> : null}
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

function WorkSection({
  items,
  reports = [],
  fetchBodies,
  onInspect,
  agent = false,
}: {
  onInspect?: () => void;
  agent?: boolean;
  items: readonly WorkItem[];
  reports?: readonly { id: string; text: string; afterTools: number }[];
  fetchBodies?: FetchToolBodies;
}) {
  const c = usePalette();
  const rows: React.ReactNode[] = [];
  let reportIndex = 0;
  for (let index = 0; index <= items.length; index++) {
    while (
      reportIndex < reports.length &&
      Math.min(items.length, reports[reportIndex].afterTools) <= index
    ) {
      const report = reports[reportIndex++];
      rows.push(
        <View key={`report:${report.id}`} style={styles.step}>
          <NativeIcon name="person.crop.rectangle" size={15} color={c.quiet} />
          <View style={styles.reportBody}>
            <AgentMarkdown content={report.text} />
          </View>
        </View>,
      );
    }
    if (index < items.length) {
      const item = items[index];
      rows.push(
        <WorkItemRow
          key={`tool:${item.id}`}
          item={item}
          fetchBodies={fetchBodies}
          agent={agent}
          onInspect={onInspect}
        />,
      );
    }
  }
  return <View style={styles.section}>{rows}</View>;
}

const stepIcons: Record<Category, SFSymbol> = {
  read: "doc.text",
  searched: "magnifyingglass",
  web: "globe",
  ran: "terminal",
  edited: "pencil.and.outline",
  planned: "list.bullet",
  spawned: "person.2",
  other: "wrench",
};

function WorkItemRow({
  item,
  fetchBodies,
  agent,
  onInspect,
}: {
  item: WorkItem;
  fetchBodies?: FetchToolBodies;
  agent: boolean;
  onInspect?: () => void;
}) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const [retry, setRetry] = useState(0);
  const [result, setResult] = useState<Awaited<ReturnType<FetchToolBodies>> | null>(null);
  const [state, setState] = useState<"idle" | "loading" | "error">("idle");
  const detail = item.detail;
  const inputId = detail?.inputElided ? detail.inputBlockId : undefined;
  const outputId = detail?.outputElided ? detail.resultBlockId : undefined;
  useEffect(() => {
    // Reset stale bodies before starting a different block request.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setResult(null);
    if (!open || !fetchBodies || (!inputId && !outputId)) {
      setState("idle");
      return;
    }
    const controller = new AbortController();
    setState("loading");
    fetchBodies(
      [inputId, outputId].filter((id): id is string => !!id),
      { signal: controller.signal },
    )
      .then((value) => {
        if (!controller.signal.aborted) {
          setResult(value);
          setState("idle");
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) setState("error");
      });
    return () => controller.abort();
  }, [open, fetchBodies, inputId, outputId, retry]);
  const canOpen = !!detail && !!fetchBodies;
  const input = detail?.inputElided
    ? inputId
      ? result?.bodies[inputId]?.input
      : undefined
    : detail?.input;
  const outputBody = outputId ? result?.bodies[outputId] : undefined;
  const output = detail?.outputElided ? outputBody?.content : detail?.output;
  const unavailableInput = !!detail?.inputElided && (!inputId || (!!result && input === undefined));
  const unavailableOutput =
    !!detail?.outputElided && (!outputId || (!!result && output === undefined));
  return (
    <View style={[styles.item, { borderColor: c.border }]}>
      <Pressable
        accessibilityRole={canOpen ? "button" : undefined}
        accessibilityLabel={canOpen ? `${item.label || item.name || "Unnamed"} details` : undefined}
        accessibilityState={canOpen ? { expanded: open } : undefined}
        disabled={!canOpen}
        onPress={() => {
          onInspect?.();
          setOpen((value) => !value);
        }}
        style={styles.step}
      >
        <NativeIcon
          name={agent ? "person.2" : stepIcons[category(item.name)]}
          size={15}
          color={item.status === "failed" ? c.danger : c.quiet}
        />
        <Text style={[styles.stepLabel, { color: c.ink }]}>
          {item.label || item.name || "Unnamed"}
        </Text>
        {item.status !== "completed" && item.status !== "unknown" ? (
          <Text style={[styles.status, { color: item.status === "failed" ? c.danger : c.quiet }]}>
            {statusLabels[item.status.toLowerCase()] ?? "Status unavailable"}
          </Text>
        ) : null}
        {canOpen ? (
          <NativeIcon name={open ? "chevron.down" : "chevron.right"} size={11} color={c.quiet} />
        ) : null}
      </Pressable>
      {open && canOpen ? (
        <View style={styles.detail}>
          {state === "loading" ? (
            <Text style={{ color: c.quiet }}>Loading tool details…</Text>
          ) : null}
          {state === "error" ? (
            <Pressable accessibilityRole="button" onPress={() => setRetry((n) => n + 1)}>
              <Text style={{ color: c.quiet }}>Could not load tool details. Tap to retry.</Text>
            </Pressable>
          ) : null}
          <Text style={[styles.itemName, { color: c.ink }]}>Input</Text>
          <CodeBlock
            content={formatToolBody(
              unavailableInput
                ? "Unavailable"
                : input ||
                    (detail?.inputElided && state === "loading"
                      ? "Loading…"
                      : detail?.inputElided && state === "error"
                        ? "Unavailable"
                        : "Empty"),
              inputId ? result?.bodies[inputId]?.truncated : false,
            )}
          />
          <Text style={[styles.itemName, { color: c.ink }]}>Result</Text>
          <CodeBlock
            content={formatToolBody(
              unavailableOutput
                ? "Unavailable"
                : output ||
                    (detail?.outputElided && state === "loading"
                      ? "Loading…"
                      : detail?.outputElided && state === "error"
                        ? "Unavailable"
                        : "Empty"),
              detail?.outputElided ? outputBody?.truncated : detail?.outputTruncated,
            )}
          />
          {(detail?.outputElided ? outputBody?.truncated : detail?.outputTruncated) ? (
            <Text style={{ color: c.quiet }}>Result truncated</Text>
          ) : null}
        </View>
      ) : null}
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

  inlineContent: {
    marginLeft: 7,
    paddingLeft: 12,
    paddingBottom: 8,
    borderLeftWidth: StyleSheet.hairlineWidth,
  },
  detail: { paddingLeft: 23, paddingVertical: 8, gap: 6 },
  section: { gap: 0 },
  item: { minWidth: 0 },
  step: { minHeight: 44, paddingVertical: 7, flexDirection: "row", alignItems: "center", gap: 8 },
  stepLabel: { fontSize: 14, flex: 1, minWidth: 0 },
  reportBody: { flex: 1, minWidth: 0 },
  itemName: { fontSize: 15, fontWeight: "500" },
  status: { fontSize: 13, fontVariant: ["tabular-nums"] },
});
