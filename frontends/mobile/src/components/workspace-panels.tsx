import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { Pressable, ScrollView, StyleSheet, Text, View } from "react-native";

import type { ProjectGroup } from "../gen/reliant/v1/project_group_pb";
import type { Project } from "../gen/reliant/v1/project_pb";
import { RunDisplayState, RunOutcome } from "../gen/reliant/v1/run_pb";
import { runs } from "../lib/chats";
import { usePollInterval } from "../shell/context";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { LibraryFooter } from "./library-footer";
import { ForgeSelector } from "./forge-selector";
import { NativeIcon, NativeIconButton } from "./native-icon";
import { OrganizationAlerts } from "./organization-alerts";
import { OrganizationIssues } from "./organization-issues";
import { OrganizationPromotions } from "./organization-promotions";
import type { Organization } from "../lib/organizations";

const runStatus: Record<RunDisplayState, string> = {
  [RunDisplayState.UNSPECIFIED]: "Status unavailable",
  [RunDisplayState.QUEUED]: "Queued",
  [RunDisplayState.RUNNING]: "Running",
  [RunDisplayState.NEEDS_INPUT]: "Needs input",
  [RunDisplayState.PAUSED]: "Paused",
  [RunDisplayState.COMPLETED]: "Completed",
  [RunDisplayState.FAILED]: "Failed",
  [RunDisplayState.CANCELLED]: "Cancelled",
  [RunDisplayState.WAITING_FOR_MACHINE]: "Waiting for machine",
};

function PanelRow({
  title,
  subtitle,
  active,
  onPress,
}: {
  title: string;
  subtitle?: string;
  active?: boolean;
  onPress: () => void;
}) {
  const c = usePalette();
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityState={active === undefined ? undefined : { selected: active }}
      onPress={onPress}
      style={({ pressed }) => [
        styles.row,
        { borderColor: c.border, backgroundColor: pressed ? c.surface : undefined },
      ]}
    >
      <View style={styles.copy}>
        <Text style={[styles.title, { color: c.ink }]}>{title}</Text>
        {subtitle ? <Text style={[styles.meta, { color: c.quiet }]}>{subtitle}</Text> : null}
      </View>
      <NativeIcon
        name={active ? "checkmark" : "chevron.right"}
        size={14}
        color={active ? c.action : c.quiet}
      />
    </Pressable>
  );
}

export function ProjectPicker({
  projects,
  groups = [],
  selected,
  selectedGroup,
  loading,
  failed,
  onRetry,
  onPick,
  onPickGroup,
  onCancel,
}: {
  projects: Project[];
  groups?: readonly ProjectGroup[];
  selected?: string;
  selectedGroup?: string;
  loading: boolean;
  failed: boolean;
  onRetry: () => void;
  onPick: (id?: string) => void;
  onPickGroup?: (group: ProjectGroup) => void;
  onCancel: () => void;
}) {
  const c = usePalette();
  return (
    <View style={styles.pane}>
      <View style={[styles.header, { borderColor: c.border }]}>
        <Text accessibilityRole="header" style={[styles.heading, { color: c.ink }]}>
          Projects
        </Text>
        <NativeIconButton name="xmark" label="Cancel project selection" onPress={onCancel} />
      </View>
      <PanelBody>
        <PanelRow
          title="All projects"
          active={!selected && !selectedGroup}
          onPress={() => onPick()}
        />
        {groups.length ? (
          <>
            <Text accessibilityRole="header" style={[styles.meta, { color: c.quiet }]}>
              Groups
            </Text>
            {groups.map((group) => (
              <PanelRow
                key={group.id}
                title={group.name}
                subtitle={`${group.memberProjectIds.length} ${group.memberProjectIds.length === 1 ? "project" : "projects"}`}
                active={group.id === selectedGroup}
                onPress={() => onPickGroup?.(group)}
              />
            ))}
            <Text accessibilityRole="header" style={[styles.meta, { color: c.quiet }]}>
              Projects
            </Text>
          </>
        ) : null}
        {loading ? <Text style={{ color: c.quiet }}>Loading projects…</Text> : null}
        {failed ? <Action label="Retry projects" colors={c} onPress={onRetry} /> : null}
        {projects.map(({ id, name }) => (
          <PanelRow
            key={id}
            title={name || "Untitled project"}
            active={id === selected}
            onPress={() => onPick(id)}
          />
        ))}
      </PanelBody>
    </View>
  );
}

export function RunsPanel({
  orgId,
  projectId,
  projectNames,
  openChat,
  openRunDetails,
}: {
  orgId?: string;
  projectId?: string;
  projectNames: ReadonlyMap<string, string>;
  openChat: (id: string) => void;
  openRunDetails?: (sessionId: string) => void;
}) {
  const c = usePalette();
  const poll = usePollInterval(15_000);
  const list = useQuery({
    queryKey: ["workspace-runs", projectId ?? ""],
    queryFn: ({ signal }) => runs.listRuns({ orgId, projectId, limit: 50 }, { signal }),
    refetchInterval: poll,
  });
  return (
    <PanelBody>
      {list.isPending ? <Text style={{ color: c.quiet }}>Loading runs…</Text> : null}
      {list.isError ? (
        <Action label="Retry runs" colors={c} onPress={() => void list.refetch()} />
      ) : null}
      {list.data?.runs.length === 0 ? (
        <Text style={{ color: c.quiet }}>No recent runs.</Text>
      ) : null}
      {list.data?.runs.map((run) => {
        const status =
          run.runOutcome === RunOutcome.FAILURE_HANDLED
            ? "Completed with issues"
            : runStatus[run.displayState];
        return (
          <View key={run.id}>
            <PanelRow
              title={run.title || "Untitled run"}
              subtitle={[status, projectNames.get(run.projectId)].filter(Boolean).join(" · ")}
              onPress={() => openChat(run.sessionId || run.id)}
            />
            {orgId && run.sessionId && openRunDetails ? (
              <Action
                label="Run details"
                colors={c}
                onPress={() => openRunDetails(run.sessionId)}
              />
            ) : null}
          </View>
        );
      })}
    </PanelBody>
  );
}

export function WorkspaceSettings({
  email,
  logout,
  organization,
}: {
  email?: string;
  logout: () => void;
  organization?: Organization;
}) {
  const c = usePalette();
  return (
    <PanelBody>
      <Text accessibilityRole="header" style={[styles.heading, { color: c.ink }]}>
        Account
      </Text>
      <Text style={{ color: c.quiet }}>{email || "Signed in to Reliant"}</Text>
      {organization ? <ForgeSelector key={`forge:${organization.id}`} org={organization} /> : null}
      {organization ? (
        <OrganizationAlerts key={`alerts:${organization.id}`} org={organization} />
      ) : null}
      {organization ? (
        <OrganizationIssues key={`issues:${organization.id}`} org={organization} />
      ) : null}
      {organization ? (
        <OrganizationPromotions key={`promotions:${organization.id}`} org={organization} />
      ) : null}
      <LibraryFooter logout={logout} />
    </PanelBody>
  );
}

function PanelBody({ children }: { children: ReactNode }) {
  return (
    <ScrollView keyboardShouldPersistTaps="handled" contentContainerStyle={styles.content}>
      {children}
    </ScrollView>
  );
}

const styles = StyleSheet.create({
  pane: { flex: 1 },
  header: {
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "space-between",
    minHeight: 52,
    paddingHorizontal: 16,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  heading: { fontSize: 18, fontWeight: "600" },
  content: { padding: 16, gap: 7, width: "100%", maxWidth: 680, alignSelf: "center" },
  row: {
    minHeight: 52,
    flexDirection: "row",
    alignItems: "center",
    gap: 10,
    paddingVertical: 9,
    paddingHorizontal: 4,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
  copy: { flex: 1 },
  title: { fontSize: 16, fontWeight: "500" },
  meta: { fontSize: 13, marginTop: 2 },
});
