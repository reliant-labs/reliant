import { useQuery } from "@tanstack/react-query";
import { ScrollView, StyleSheet, Text, View } from "react-native";
import { projects } from "../lib/chats";
import { usePalette } from "../lib/theme";
import { Action } from "./action";

/** A cloud session can browse history and inbox without starting a run. */
export function ReadOnlyLanding() {
  const colors = usePalette();
  const list = useQuery({
    queryKey: ["projects"],
    queryFn: ({ signal }) => projects.listProjects({ limit: 50 }, { signal }),
  });
  const visibleProjects = list.data?.projects.filter((project) => !project.systemGeneralChat) ?? [];
  return (
    <ScrollView contentContainerStyle={styles.content}>
      <Text accessibilityRole="header" style={[styles.title, { color: colors.ink }]}>
        Read-only access
      </Text>
      <Text style={{ color: colors.quiet }}>
        Browse your chats here. To start a chat, view your Inbox or make changes, use Reliant on the
        web.
      </Text>
      <Text accessibilityRole="header" style={[styles.heading, { color: colors.ink }]}>
        Projects
      </Text>
      {list.isPending ? (
        <Text style={{ color: colors.quiet }}>Loading projects…</Text>
      ) : list.isError ? (
        <View>
          <Text style={{ color: colors.quiet }}>Projects unavailable.</Text>
          <Action label="Retry projects" colors={colors} onPress={() => void list.refetch()} />
        </View>
      ) : visibleProjects.length ? (
        visibleProjects.map((project) => (
          <Text
            key={project.id}
            style={[styles.project, { color: colors.ink, borderColor: colors.border }]}
          >
            {project.name || "Untitled project"}
          </Text>
        ))
      ) : (
        <Text style={{ color: colors.quiet }}>No projects available.</Text>
      )}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  content: { padding: 24, gap: 12, width: "100%", maxWidth: 720, alignSelf: "center" },
  title: { fontSize: 22, fontWeight: "700" },
  heading: { fontSize: 17, fontWeight: "600", marginTop: 12 },
  project: { fontSize: 16, paddingVertical: 12, borderBottomWidth: StyleSheet.hairlineWidth },
});
