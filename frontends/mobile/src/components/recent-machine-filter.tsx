import {
  isMachineShown,
  machineDisplayName,
  onlyMachine,
  toggleMachine,
  NO_MACHINE,
  type MachineFilter,
} from "@reliantlabs/app-core/machine-filter";
import { useState } from "react";
import { Platform, Pressable, StyleSheet, Text, View } from "react-native";
import type { DaemonInfo } from "../gen/reliant/v1/daemon_registry_pb";
import { usePalette } from "../lib/theme";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon } from "./native-icon";

export type RecentMachineMenu = {
  machines: readonly DaemonInfo[];
  filter: MachineFilter;
  setFilter: (filter: MachineFilter) => void;
  includeNoMachine?: boolean;
  counts?: ReadonlyMap<string, number>;
};

/** Mounted only while the scoped data is safe, so losing it closes the sheet. */
export function RecentMachineFilter({ menu }: { menu: RecentMachineMenu }) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const rows = menu.machines.map((machine) => ({
    id: machine.daemonId,
    label: machineDisplayName(machine),
  }));
  if (menu.includeNoMachine || menu.filter?.includes(NO_MACHINE))
    rows.push({ id: NO_MACHINE, label: "No machine" });
  const ids = rows.map((row) => row.id);
  const shownCount = ids.filter((id) => isMachineShown(menu.filter, id)).length;
  const label = !menu.filter
    ? "All machines"
    : menu.filter.length === 1
      ? (rows.find((row) => row.id === menu.filter?.[0])?.label ?? "1 machine")
      : `${menu.filter.length} machines`;
  return (
    <>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={`Filter recent chats by machine. Showing ${label}`}
        onPress={() => setOpen(true)}
        style={styles.trigger}
      >
        {Platform.OS === "ios" ? (
          <NativeIcon name="desktopcomputer" color={menu.filter ? c.action : c.quiet} size={17} />
        ) : (
          <Text style={{ color: menu.filter ? c.action : c.quiet, fontSize: 17 }}>▣</Text>
        )}
        {menu.filter ? (
          <Text numberOfLines={1} style={[styles.triggerLabel, { color: c.action }]}>
            {label}
          </Text>
        ) : null}
      </Pressable>
      <ChatSheet visible={open} onClose={() => setOpen(false)} title="Filter recent chats">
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
        <Text style={[styles.caption, { color: c.quiet }]}>Show recent chats on</Text>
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
      </ChatSheet>
    </>
  );
}

const styles = StyleSheet.create({
  trigger: {
    minWidth: 44,
    minHeight: 44,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "center",
    gap: 5,
    paddingHorizontal: 8,
  },
  triggerLabel: { fontSize: 12, fontWeight: "600", maxWidth: 110 },
  row: { minHeight: 48, flexDirection: "row", alignItems: "center" },
  choice: { minHeight: 48, flex: 1, flexDirection: "row", alignItems: "center", gap: 8 },
  check: { width: 24, textAlign: "center", fontSize: 16 },
  label: { flex: 1, fontSize: 15 },
  caption: { fontSize: 13, marginTop: 8 },
  only: { minHeight: 44, minWidth: 48, justifyContent: "center", alignItems: "center" },
});
