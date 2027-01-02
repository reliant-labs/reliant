import { useEffect, useState } from "react";
import { ActivityIndicator, Platform, Pressable, StyleSheet, Text, View } from "react-native";
import { spawnIsLive, spawnLabel, type SpawnActivity } from "../lib/spawn-activity";
import { usePalette } from "../lib/theme";
import type { AgentRef, OpenAgentThread } from "../lib/use-agent-threads";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon } from "./native-icon";
import { InputSurface } from "./text-field";

/** One agent: its name, what it is doing and for how long. A tap opens its thread, once it has one. */
export function SpawnActivityRow({
  spawn,
  active,
  onOpen,
}: {
  spawn: SpawnActivity;
  active: boolean;
  onOpen?: OpenAgentThread;
}) {
  const colors = usePalette();
  const live = spawnIsLive(spawn.status);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!live || !active || !spawn.startedAt) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [live, active, spawn.startedAt]);
  const start = Date.parse(spawn.startedAt || "");
  const end = live ? now : Date.parse(spawn.completedAt || "");
  const seconds =
    Number.isFinite(start) && Number.isFinite(end) && end >= start
      ? Math.floor((end - start) / 1000)
      : undefined;
  const elapsed =
    seconds === undefined
      ? ""
      : `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
  const label = (live && spawn.activity) || spawnLabel(spawn);
  const { id, name } = spawn;
  const open = id && onOpen ? () => onOpen({ id, name }) : undefined;
  return (
    <Pressable
      accessible
      accessibilityRole={open ? "button" : undefined}
      accessibilityLabel={`${name}, ${label}${elapsed ? `, ${elapsed}` : ""}`}
      accessibilityHint={open ? "Opens this agent’s thread" : undefined}
      onPress={open}
      style={({ pressed }) => [styles.row, { opacity: pressed && open ? 0.6 : 1 }]}
    >
      {live ? <ActivityIndicator size="small" color={colors.quiet} /> : null}
      <View style={styles.text}>
        <Text style={[styles.name, { color: colors.ink }]}>{name}</Text>
        <Text
          style={{ color: spawn.status.toLowerCase() === "failed" ? colors.danger : colors.quiet }}
        >
          {label}
          {elapsed ? ` · ${elapsed}` : ""}
        </Text>
      </View>
      {open ? <NativeIcon name="chevron.right" size={12} color={colors.quiet} /> : null}
    </Pressable>
  );
}

/**
 * The line above the composer while agents work. One agent opens at once;
 * several are listed first. Mounted without any too, so a sheet left open
 * while the last one finishes says so instead of vanishing.
 */
export function ActiveSpawnRoster({
  agents,
  active,
  onOpen,
}: {
  agents: (SpawnActivity & { id: string })[];
  active: boolean;
  onOpen: OpenAgentThread;
}) {
  const colors = usePalette();
  const [listing, setListing] = useState(false);
  const [chosen, setChosen] = useState<AgentRef>();
  // The list holds agents that other agents started, and doesn't say which.
  const open = ({ id, name }: AgentRef) => onOpen({ id, name }, { listed: true });
  const choose = (agent: AgentRef) => {
    setListing(false);
    // The thread hides the chat, so the sheet over it goes first.
    if (Platform.OS === "ios") setChosen(agent);
    else open(agent);
  };
  const label = `${agents.length} ${agents.length === 1 ? "agent" : "agents"} working`;
  return (
    <>
      {agents.length ? (
        <InputSurface style={styles.surface}>
          <Pressable
            accessibilityRole="button"
            accessibilityLabel={label}
            accessibilityHint={agents.length === 1 ? "Opens its thread" : "Lists them"}
            onPress={() => (agents.length === 1 ? open(agents[0]) : setListing(true))}
            style={({ pressed }) => [styles.strip, { opacity: pressed ? 0.6 : 1 }]}
          >
            <NativeIcon name="person.2" size={16} color={colors.quiet} />
            <Text style={[styles.stripLabel, { color: colors.ink }]}>{label}</Text>
            <NativeIcon name="chevron.right" size={12} color={colors.quiet} />
          </Pressable>
        </InputSurface>
      ) : null}
      <ChatSheet
        visible={listing}
        onClose={() => setListing(false)}
        onDismiss={() => {
          setChosen(undefined);
          if (chosen) open(chosen);
        }}
        title="Agents working"
      >
        {agents.map((spawn) => (
          <SpawnActivityRow
            key={spawn.id}
            spawn={spawn}
            active={active && listing}
            onOpen={choose}
          />
        ))}
        {agents.length ? null : (
          <Text style={{ color: colors.quiet }}>No agents are working now.</Text>
        )}
      </ChatSheet>
    </>
  );
}

const styles = StyleSheet.create({
  surface: { width: "100%", maxWidth: 720, alignSelf: "center", borderRadius: 22 },
  strip: {
    minHeight: 44,
    paddingHorizontal: 14,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
  },
  stripLabel: { flex: 1, fontSize: 14, fontWeight: "500" },
  row: {
    minHeight: 44,
    flexDirection: "row",
    alignItems: "center",
    gap: 10,
    paddingVertical: 6,
  },
  text: { flex: 1, minWidth: 0, gap: 2 },
  name: { fontSize: 14, fontWeight: "600" },
});
