import {
  isMachineShown,
  machineDisplayName,
  onlyMachine,
  toggleMachine,
  NO_MACHINE,
  type MachineFilter,
} from "@reliantlabs/app-core/machine-filter";
import { Pressable, StyleSheet, Text, View } from "react-native";
import type { DaemonInfo } from "../gen/reliant/v1/daemon_registry_pb";
import { usePalette } from "../lib/theme";

export type RecentMachineMenu = {
  machines: readonly DaemonInfo[];
  filter: MachineFilter;
  setFilter: (filter: MachineFilter) => void;
  includeNoMachine?: boolean;
  counts?: ReadonlyMap<string, number>;
};

const machineRows = (menu: RecentMachineMenu) => {
  const rows = menu.machines.map((machine) => ({
    id: machine.daemonId,
    label: machineDisplayName(machine),
  }));
  if (menu.includeNoMachine || menu.filter?.includes(NO_MACHINE))
    rows.push({ id: NO_MACHINE, label: "No machine" });
  return rows;
};

/** What the machine filter shows, in a few words. */
export function machineFilterLabel(menu: RecentMachineMenu) {
  if (!menu.filter) return "All machines";
  if (menu.filter.length > 1) return `${menu.filter.length} machines`;
  return machineRows(menu).find((row) => row.id === menu.filter?.[0])?.label ?? "1 machine";
}

/** The machines whose chats are listed: a section of the chat list's menu. */
export function MachineChoices({ menu }: { menu: RecentMachineMenu }) {
  const c = usePalette();
  const rows = machineRows(menu);
  const ids = rows.map((row) => row.id);
  const shownCount = ids.filter((id) => isMachineShown(menu.filter, id)).length;
  return (
    <View>
      <Text accessibilityRole="header" style={[styles.heading, { color: c.quiet }]}>
        Machines
      </Text>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="All machines"
        accessibilityState={{ selected: !menu.filter }}
        onPress={() => menu.setFilter(null)}
        style={styles.row}
      >
        <Text style={[styles.check, { color: c.action }]}>{!menu.filter ? "✓" : ""}</Text>
        <Text style={[styles.label, { color: c.ink }]}>All machines</Text>
      </Pressable>
      {rows.map((row) => {
        const shown = isMachineShown(menu.filter, row.id);
        const locked = shown && shownCount === 1;
        return (
          <View key={row.id} style={styles.row}>
            <Pressable
              accessibilityRole="checkbox"
              accessibilityLabel={row.label}
              accessibilityHint={
                menu.counts?.get(row.id) ? `${menu.counts.get(row.id)} chats need you` : undefined
              }
              accessibilityState={{ checked: shown, disabled: locked }}
              disabled={locked}
              onPress={() => menu.setFilter(toggleMachine(menu.filter, row.id, ids))}
              style={styles.choice}
            >
              <Text style={[styles.check, { color: c.action }]}>{shown ? "✓" : ""}</Text>
              <Text numberOfLines={1} style={[styles.label, { color: c.ink }]}>
                {row.label}
              </Text>
              {menu.counts?.get(row.id) ? (
                <Text style={{ color: c.quiet }}>{menu.counts.get(row.id)}</Text>
              ) : null}
            </Pressable>
            <Pressable
              accessibilityRole="button"
              accessibilityLabel={`Show only ${row.label}`}
              onPress={() => menu.setFilter(onlyMachine(row.id, ids))}
              style={styles.only}
            >
              <Text style={{ color: c.action }}>Only</Text>
            </Pressable>
          </View>
        );
      })}
    </View>
  );
}

const styles = StyleSheet.create({
  heading: { fontSize: 13, fontWeight: "600", marginTop: 12, marginBottom: 2 },
  row: { minHeight: 48, flexDirection: "row", alignItems: "center" },
  choice: { minHeight: 48, flex: 1, flexDirection: "row", alignItems: "center", gap: 8 },
  check: { width: 24, textAlign: "center", fontSize: 16 },
  label: { flex: 1, fontSize: 15 },
  only: { minHeight: 44, minWidth: 48, justifyContent: "center", alignItems: "center" },
});
