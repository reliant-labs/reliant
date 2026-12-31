import { useEffect, useState } from "react";
import { formatTurnWorkCounts, formatTurnWorkElapsed, formatTurnWorkHeadline, turnWorkElapsed, type TurnWorkCounts } from "@reliantlabs/app-core/turn-work";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";
import type { TurnWork } from "../lib/turn-work";
import type { SFSymbol } from "expo-symbols";

import { usePalette } from "../lib/theme";
import { activityStepLabel } from "../lib/activity-step-label";
import { NativeIcon } from "./native-icon";
import { AgentMarkdown } from "./agent-markdown";

const PREVIEW_LIMIT = 12_000;

function capPreview(content: string): string {
  if (content.length <= PREVIEW_LIMIT) return content;
  let end = PREVIEW_LIMIT;
  const last = content.charCodeAt(end - 1);
  if (last >= 0xd800 && last <= 0xdbff) end--;
  return content.slice(0, end);
}

// Never parse an incomplete or oversized body.
function formatToolBody(content: string, truncated = false): string {
  if (content.length > PREVIEW_LIMIT) return capPreview(content);
  if (truncated || !/^[\s]*[\[{]/.test(content)) return content;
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
    if (formatted.length > PREVIEW_LIMIT) return content;
  }
  return formatted;
}

const fetchKeys = new WeakMap<FetchToolBodies, number>();
let nextFetchKey = 0;
function fetchKey(fetch: FetchToolBodies): number {
  let key = fetchKeys.get(fetch);
  if (key === undefined) {
    key = ++nextFetchKey;
    fetchKeys.set(fetch, key);
  }
  return key;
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

function summary(work: TurnWork, live: boolean) {
  const counts: TurnWorkCounts = { read: 0, searched: 0, web: 0, ran: 0, edited: 0, planned: 0, spawned: 0, other: 0 };
  for (const tool of work.tools) counts[category(tool.name)]++;
  const countText = formatTurnWorkCounts({ counts }, { messages: work.reports?.length });
  const failed = work.tools.filter((item) =>
    ["failed", "denied"].includes(item.status.toLowerCase()),
  ).length;
  const current =
    [...work.tools].reverse().find((item) => liveStatuses.has(item.status.toLowerCase())) ??
    work.tools[work.tools.length - 1];
  const runningAgents = work.agents.filter((item) =>
    liveStatuses.has(item.status.toLowerCase()),
  ).length;
  const headline = formatTurnWorkHeadline({
    spawnsRunning: runningAgents,
    current: current
      ? liveStatuses.has(current.status.toLowerCase())
        ? (current.liveLabel ?? activityStepLabel(current.name, undefined, "live"))
        : (current.label ?? activityStepLabel(current.name, undefined, "done"))
      : undefined,
  }, { live });
  return {
    headline,
    countText,
    failed: failed ? countLabel(failed, "failed step", "failed steps") : "",
  };
}

function elapsed(work: TurnWork, live: boolean, now: number): string | undefined {
  const start = work.startedAt ? Date.parse(work.startedAt) : NaN;
  const end = live ? now : work.completedAt ? Date.parse(work.completedAt) : NaN;
  return formatTurnWorkElapsed(turnWorkElapsed(
    Number.isFinite(start) ? start : null,
    Number.isFinite(end) ? end : null,
    live,
    now,
  )) ?? undefined;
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
        workId={work.id}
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
  workId,
  reports = [],
  fetchBodies,
  onInspect,
  agent = false,
}: {
  onInspect?: () => void;
  agent?: boolean;
  items: readonly WorkItem[];
  workId?: string;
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
      const detail = item.detail;
      // Only identity belongs in the key. Inline previews can change without
      // remounting the row or invalidating hydration of the same blocks.
      const detailKey = JSON.stringify([
        workId,
        item.id,
        !!detail,
        detail?.inputBlockId,
        detail?.resultBlockId,
        !!detail?.inputElided,
        !!detail?.outputElided,
      ]);
      rows.push(
        <WorkItemRow
          key={detailKey}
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
  const detail = item.detail;
  const canOpen = !!detail && !!fetchBodies;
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
      {open && canOpen && detail && fetchBodies ? (
        <ToolDetails key={fetchKey(fetchBodies)} detail={detail} fetchBodies={fetchBodies} />
      ) : null}
    </View>
  );
}

function ToolDetails({ detail, fetchBodies }: { detail: NonNullable<WorkItem["detail"]>; fetchBodies: FetchToolBodies }) {
  const c = usePalette();
  const [retry, setRetry] = useState(0);
  const [loaded, setLoaded] = useState<{ fetch: FetchToolBodies; value?: Awaited<ReturnType<FetchToolBodies>>; error?: boolean } | null>(null);
  const inputId = detail.inputElided ? detail.inputBlockId : undefined;
  const outputId = detail.outputElided ? detail.resultBlockId : undefined;
  useEffect(() => {
    if (!inputId && !outputId) return;
    const controller = new AbortController();
    fetchBodies([...new Set([inputId, outputId].filter((id): id is string => !!id))], { signal: controller.signal })
      .then((value) => { if (!controller.signal.aborted) setLoaded({ fetch: fetchBodies, value }); })
      .catch(() => { if (!controller.signal.aborted) setLoaded({ fetch: fetchBodies, error: true }); });
    return () => controller.abort();
  }, [fetchBodies, inputId, outputId, retry]);
  const current = loaded?.fetch === fetchBodies ? loaded : null;
  const result = current?.value;
  const state = current?.error ? "error" : result || (!inputId && !outputId) ? "idle" : "loading";
  const body = (id: string | undefined) => {
    if (!id || result?.notFound.includes(id)) return undefined;
    const candidate = result?.bodies[id];
    return candidate?.blockId === id ? candidate : undefined;
  };
  const inputBody = body(inputId);
  const outputBody = body(outputId);
  const input = detail.inputElided ? inputBody?.input : detail.input;
  const output = detail.outputElided ? outputBody?.content : detail.output;
  const unavailableInput = !!detail.inputElided && (!inputId || (!!result && input === undefined));
  const unavailableOutput = !!detail.outputElided && (!outputId || (!!result && output === undefined));
  return (
        <View style={styles.detail}>
          {state === "loading" ? (
            <Text style={{ color: c.quiet }}>Loading tool details…</Text>
          ) : null}
          {state === "error" ? (
            <Pressable accessibilityRole="button" onPress={() => { setLoaded(null); setRetry((n) => n + 1); }}>
              <Text style={{ color: c.quiet }}>Could not load tool details. Tap to retry.</Text>
            </Pressable>
          ) : null}
          <Text style={[styles.itemName, { color: c.ink }]}>Input</Text>
          <Text selectable style={{ color: c.ink }}>{formatToolBody(
              unavailableInput
                ? "Unavailable"
                : input ||
                    (detail?.inputElided && state === "loading"
                      ? "Loading…"
                      : detail?.inputElided && state === "error"
                        ? "Unavailable"
                        : "Empty"),
              inputBody?.truncated,
            )}</Text>
          <Text style={[styles.itemName, { color: c.ink }]}>Result</Text>
          <Text selectable style={{ color: c.ink }}>{formatToolBody(
              unavailableOutput
                ? "Unavailable"
                : output ||
                    (detail?.outputElided && state === "loading"
                      ? "Loading…"
                      : detail?.outputElided && state === "error"
                        ? "Unavailable"
                        : "Empty"),
              detail?.outputElided ? outputBody?.truncated : detail?.outputTruncated,
            )}</Text>
          {(detail?.outputElided ? outputBody?.truncated : detail?.outputTruncated) || (output?.length ?? 0) > PREVIEW_LIMIT ? (
            <Text style={{ color: c.quiet }}>Result truncated</Text>
          ) : null}
          {(input?.length ?? 0) > PREVIEW_LIMIT ? <Text style={{ color: c.quiet }}>Input truncated</Text> : null}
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
