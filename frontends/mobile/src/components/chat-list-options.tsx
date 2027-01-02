import { CHAT_SORT_OPTIONS } from "@reliantlabs/app-core";
import { useState } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";

import type { ChatShow, useSidebarView } from "../lib/sidebar-view";
import { usePalette } from "../lib/theme";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon } from "./native-icon";
import {
  MachineChoices,
  machineFilterLabel,
  type RecentMachineMenu,
} from "./recent-machine-filter";

export type SidebarViewControls = ReturnType<typeof useSidebarView>;

const SHOW: { value: ChatShow; label: string; detail?: string }[] = [
  { value: "all", label: "All chats" },
  {
    value: "active",
    label: "Active chats",
    detail: "Running, waiting on you, failed or unread",
  },
  { value: "archived", label: "Archived chats" },
];

/** The chat list's one menu: which chats it shows, their order, and their machines. */
export function ChatListOptions({
  controls,
  machineMenu,
}: {
  controls: SidebarViewControls;
  machineMenu?: RecentMachineMenu;
}) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const { view, setShow, setSort } = controls;
  // What narrows the list is named beside the icon, so a short list explains itself.
  const narrowed = [
    view.show === "active" ? "Active" : view.show === "archived" ? "Archived" : "",
    machineMenu?.filter && view.show !== "archived" ? machineFilterLabel(machineMenu) : "",
  ]
    .filter(Boolean)
    .join(" · ");
  const tint = narrowed ? c.action : c.quiet;
  return (
    <>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={`Filter and sort chats. Showing ${narrowed || "all chats"}`}
        onPress={() => setOpen(true)}
        style={styles.trigger}
      >
        {narrowed ? (
          <Text numberOfLines={1} style={[styles.narrowed, { color: tint }]}>
            {narrowed}
          </Text>
        ) : null}
        <NativeIcon name="line.3.horizontal.decrease" color={tint} size={17} />
      </Pressable>
      <ChatSheet visible={open} onClose={() => setOpen(false)} title="Chat list">
        <Choices
          title="Show"
          options={SHOW}
          value={view.show}
          onPick={(value) => {
            setShow(value);
            setOpen(false);
          }}
        />
        {view.show !== "archived" ? (
          <>
            <Choices
              title="Sort"
              options={CHAT_SORT_OPTIONS}
              value={view.sort}
              onPick={(value) => {
                setSort(value);
                setOpen(false);
              }}
            />
            {machineMenu ? <MachineChoices menu={machineMenu} /> : null}
          </>
        ) : null}
      </ChatSheet>
    </>
  );
}

function Choices<T extends string>({
  title,
  options,
  value,
  onPick,
}: {
  title: string;
  options: readonly { value: T; label: string; detail?: string }[];
  value: T;
  onPick: (value: T) => void;
}) {
  const c = usePalette();
  return (
    <View accessibilityRole="radiogroup" accessibilityLabel={title}>
      <Text accessibilityRole="header" style={[styles.heading, { color: c.quiet }]}>
        {title}
      </Text>
      {options.map((option) => {
        const checked = option.value === value;
        return (
          <Pressable
            key={option.value}
            accessibilityRole="radio"
            accessibilityLabel={option.label}
            accessibilityHint={option.detail}
            accessibilityState={{ checked }}
            onPress={() => onPick(option.value)}
            style={styles.row}
          >
            <Text style={[styles.check, { color: c.action }]}>{checked ? "✓" : ""}</Text>
            <View style={styles.copy}>
              <Text style={[styles.label, { color: c.ink }]}>{option.label}</Text>
              {option.detail ? (
                <Text style={[styles.detail, { color: c.quiet }]}>{option.detail}</Text>
              ) : null}
            </View>
          </Pressable>
        );
      })}
    </View>
  );
}

const styles = StyleSheet.create({
  trigger: {
    minWidth: 44,
    minHeight: 44,
    flexShrink: 1,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "center",
    gap: 6,
    paddingHorizontal: 12,
  },
  narrowed: { flexShrink: 1, fontSize: 13, fontWeight: "600" },
  heading: { fontSize: 13, fontWeight: "600", marginTop: 12, marginBottom: 2 },
  row: { minHeight: 44, flexDirection: "row", alignItems: "center", gap: 8, paddingVertical: 6 },
  check: { width: 24, textAlign: "center", fontSize: 16 },
  copy: { flex: 1, gap: 2 },
  label: { fontSize: 15 },
  detail: { fontSize: 13 },
});
