import type { SFSymbol } from "expo-symbols";
import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { usePalette } from "../lib/theme";
import type { ChatNotice } from "../lib/use-chat-commands";
import { NativeIcon } from "./native-icon";

/** What the sheets that place a chat need from the chat commands. */
export type PlacementHost = {
  orgId?: string;
  isOpen: (chatId: string) => boolean;
  show: (chat: Chat) => void;
  run: (
    chatId: string,
    problem: string | ((error: unknown) => string),
    change: () => Promise<void>,
    report?: (message: string) => void,
  ) => Promise<void>;
  notify: Dispatch<SetStateAction<ChatNotice | undefined>>;
};

/**
 * One change made from a sheet. It is reported in the sheet while the sheet is
 * there, and in the notice bar once the person has closed it.
 */
export function useSheetChange(
  { run, notify }: PlacementHost,
  chatId: string,
  onClose: () => void,
) {
  const [doing, setDoing] = useState("");
  const [error, setError] = useState("");
  const working = useRef(false);
  const live = useRef(true);
  useEffect(() => {
    live.current = true;
    return () => {
      live.current = false;
    };
  }, []);
  const say = (message: string) => {
    if (live.current) setDoing(message);
    else notify({ message, pending: true });
  };
  async function change(
    first: string,
    problem: string | ((error: unknown) => string),
    action: () => Promise<void>,
  ) {
    if (working.current) return;
    working.current = true;
    setError("");
    setDoing(first);
    await run(chatId, problem, action, (message) => {
      if (live.current) setError(message);
      else notify({ message, failed: true });
    });
    working.current = false;
    if (live.current) setDoing("");
  }
  return {
    /** What is being done now, if anything. */
    doing,
    error,
    clearError: () => setError(""),
    say,
    change,
    /** Whether the person is still looking at this sheet. */
    watching: () => live.current,
    /** Done: close this sheet, never one opened since. */
    finish: () => {
      if (live.current) onClose();
    },
    /** Closed by the person; what is under way goes on and says so. */
    close: () => {
      if (doing) notify({ message: doing, pending: true });
      onClose();
    },
  };
}

export function ActionRow({
  icon,
  label,
  detail,
  onPress,
}: {
  icon: SFSymbol;
  label: string;
  detail: string;
  onPress: () => void;
}) {
  const c = usePalette();
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityHint={detail}
      onPress={onPress}
      style={({ pressed }) => [styles.row, { opacity: pressed ? 0.6 : 1 }]}
    >
      <NativeIcon name={icon} size={18} color={c.quiet} />
      <View style={styles.copy}>
        <Text style={[styles.label, { color: c.ink }]}>{label}</Text>
        <Text style={[styles.detail, { color: c.quiet }]}>{detail}</Text>
      </View>
    </Pressable>
  );
}

export function ChoiceRow({
  label,
  detail,
  checked,
  disabled = false,
  onPress,
}: {
  label: string;
  detail?: string;
  checked: boolean;
  disabled?: boolean;
  onPress: () => void;
}) {
  const c = usePalette();
  return (
    <Pressable
      accessibilityRole="radio"
      accessibilityLabel={[label, detail].filter(Boolean).join(", ")}
      accessibilityState={{ checked, disabled }}
      disabled={disabled}
      onPress={onPress}
      style={[styles.row, checked && { backgroundColor: c.selected }]}
    >
      <View style={styles.copy}>
        <Text style={[styles.label, { color: disabled ? c.quiet : c.ink }]}>{label}</Text>
        {detail ? <Text style={[styles.detail, { color: c.quiet }]}>{detail}</Text> : null}
      </View>
      {checked ? <NativeIcon name="checkmark" size={16} color={c.action} /> : null}
    </Pressable>
  );
}

/** Something to know before choosing, set apart from the choices. */
export function Callout({ children }: { children: string }) {
  const c = usePalette();
  return (
    <Text
      accessibilityLiveRegion="polite"
      style={[styles.callout, { color: c.ink, backgroundColor: c.surface }]}
    >
      {children}
    </Text>
  );
}

export function Failed({ children }: { children: string }) {
  const c = usePalette();
  return (
    <Text
      accessibilityRole="alert"
      accessibilityLiveRegion="assertive"
      style={[styles.detail, { color: c.danger }]}
    >
      {children}
    </Text>
  );
}

const styles = StyleSheet.create({
  row: {
    minHeight: 56,
    flexDirection: "row",
    alignItems: "center",
    gap: 12,
    paddingHorizontal: 12,
    paddingVertical: 8,
    borderRadius: 12,
  },
  copy: { flex: 1, minWidth: 0, gap: 2 },
  label: { fontSize: 16 },
  detail: { fontSize: 14 },
  callout: { fontSize: 14, padding: 12, borderRadius: 12, overflow: "hidden" },
});
