import { useEffect, useState } from "react";
import { ActivityIndicator, Pressable, ScrollView, StyleSheet, Text, View } from "react-native";
import { spawnIsLive, type SpawnActivity } from "../lib/spawn-activity";
import { usePalette } from "../lib/theme";
import { InputSurface } from "./text-field";

export function SpawnActivityRow({ spawn, active }: { spawn: SpawnActivity; active: boolean }) {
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
  const label = live ? spawn.activity || "Running" : spawn.status;
  return (
    <View
      style={styles.row}
      accessibilityLabel={`${spawn.name}, ${spawn.activity && live ? label : spawn.status}${elapsed ? `, ${elapsed}` : ""}`}
    >
      {live ? <ActivityIndicator size="small" color={colors.quiet} /> : null}
      <Text style={[styles.name, { color: colors.ink }]}>{spawn.name}</Text>
      <Text style={{ color: colors.quiet }}>
        {label}
        {elapsed ? ` · ${elapsed}` : ""}
      </Text>
    </View>
  );
}
export function ActiveSpawnRoster({
  agents,
  active,
}: {
  agents: SpawnActivity[];
  active: boolean;
}) {
  const colors = usePalette();
  const [expanded, setExpanded] = useState(false);
  return (
    <InputSurface style={styles.roster}>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Active agents"
        accessibilityState={{ expanded }}
        onPress={() => setExpanded((value) => !value)}
        style={styles.rosterLabel}
      >
        <Text style={{ color: colors.quiet }}>
          {agents.length} active {agents.length === 1 ? "agent" : "agents"} {expanded ? "▴" : "▾"}
        </Text>
      </Pressable>
      {expanded ? (
        <ScrollView style={styles.rosterList} nestedScrollEnabled>
          {agents.map((spawn) => (
            <SpawnActivityRow key={spawn.id} spawn={spawn} active={active} />
          ))}
        </ScrollView>
      ) : null}
    </InputSurface>
  );
}

const styles = StyleSheet.create({
  roster: {
    width: "100%",
    maxWidth: 720,
    alignSelf: "center",
    borderRadius: 18,
    paddingHorizontal: 14,
  },
  rosterLabel: { minHeight: 36, justifyContent: "center" },
  rosterList: { maxHeight: 144 },
  row: { flexDirection: "row", alignItems: "center", flexWrap: "wrap", gap: 8, paddingVertical: 6 },
  name: { fontSize: 14, fontWeight: "600" },
});
