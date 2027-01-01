import { StyleSheet, Text, View } from "react-native";
import type { ForgeRecentTestRun } from "../lib/forge-recent-test-runs";
import { usePalette } from "../lib/theme";

export function ForgeRecentTestRunsPanel({ runs }: { runs: ForgeRecentTestRun[] }) {
  const c = usePalette();
  return (
    <View style={styles.list}>
      <Text style={{ color: c.ink }}>Recent recorded runs</Text>
      {runs.length === 0 ? (
        <Text style={{ color: c.quiet }}>No recorded runs for this selection.</Text>
      ) : (
        runs.map((run) => (
          <View key={run.id} style={[styles.row, { borderColor: c.border }]}>
            <Text style={{ color: c.ink }}>{run.lane || "Unnamed lane"}</Text>
            <Text style={{ color: c.quiet }}>Run {run.id}</Text>
            <Text style={{ color: c.quiet }}>{`Ingest: ${run.ingest}`}</Text>
            <Text style={{ color: c.ink }}>
              {run.ingest === "ingested" ? `Outcome: ${run.outcome}` : "Outcome: not yet available"}
            </Text>
            <Text style={{ color: c.quiet }}>
              {run.coveragePercent === null
                ? "Run coverage: not recorded"
                : `Run coverage: ${run.coveragePercent}%`}
            </Text>
            {run.commit ? <Text style={{ color: c.quiet }}>Commit: {run.commit}</Text> : null}
            {run.createdAt ? (
              <Text style={{ color: c.quiet }}>Recorded: {run.createdAt}</Text>
            ) : null}
          </View>
        ))
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  list: { gap: 8 },
  row: { gap: 3, borderWidth: 1, borderRadius: 8, padding: 10 },
});
