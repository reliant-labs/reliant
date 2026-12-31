import { useEffect, useState } from "react";
import { ActivityIndicator, StyleSheet, Text, View } from "react-native";
import { spawnIsLive, type SpawnActivity } from "../lib/spawn-activity";
import { usePalette } from "../lib/theme";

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
  return (
    <View
      style={styles.row}
      accessibilityLabel={`${spawn.name}, ${spawn.status}${elapsed ? `, ${elapsed}` : ""}`}
    >
      {live ? <ActivityIndicator size="small" color={colors.quiet} /> : null}
      <Text style={[styles.name, { color: colors.ink }]}>{spawn.name}</Text>
      <Text style={{ color: colors.quiet }}>
        {live ? "Running" : spawn.status}
        {elapsed ? ` · ${elapsed}` : ""}
      </Text>
    </View>
  );
}
const styles = StyleSheet.create({
  row: { flexDirection: "row", alignItems: "center", flexWrap: "wrap", gap: 8, paddingVertical: 6 },
  name: { fontSize: 14, fontWeight: "600" },
});
