import type { SFSymbol } from "expo-symbols";
import { useState, type ReactNode } from "react";
import {
  ActionSheetIOS,
  Platform,
  Pressable,
  StyleSheet,
  Text,
  useColorScheme,
} from "react-native";

import { usePalette } from "../lib/theme";
import { ChatSheet } from "./chat-sheet";
import { NativeIcon } from "./native-icon";

export type MenuItem = {
  label: string;
  icon: SFSymbol;
  danger?: boolean;
  onPress: () => void;
};

type Menu = {
  title?: string;
  items: readonly MenuItem[];
  /** The native view the menu belongs to, where the system can point at it. */
  anchor?: number;
};

/** A short menu of actions: the system's action sheet on iOS, a sheet elsewhere. */
export function useActionMenu(): { show: (menu: Menu) => void; element: ReactNode } {
  const c = usePalette();
  const scheme = useColorScheme();
  const [menu, setMenu] = useState<Menu>();
  const show = (next: Menu) => {
    if (!next.items.length) return;
    if (Platform.OS !== "ios") {
      setMenu(next);
      return;
    }
    const danger = next.items.findIndex((item) => item.danger);
    ActionSheetIOS.showActionSheetWithOptions(
      {
        title: next.title,
        options: [...next.items.map((item) => item.label), "Cancel"],
        cancelButtonIndex: next.items.length,
        destructiveButtonIndex: danger < 0 ? undefined : danger,
        anchor: next.anchor,
        userInterfaceStyle: scheme === "dark" ? "dark" : "light",
      },
      (index) => next.items[index]?.onPress(),
    );
  };
  const close = () => setMenu(undefined);
  const element = menu ? (
    <ChatSheet visible onClose={close} title={menu.title ?? "Actions"}>
      {menu.items.map((item) => (
        <Pressable
          key={item.label}
          accessibilityRole="button"
          onPress={() => {
            close();
            item.onPress();
          }}
          style={styles.item}
        >
          <NativeIcon name={item.icon} size={18} color={item.danger ? c.danger : c.quiet} />
          <Text style={[styles.label, { color: item.danger ? c.danger : c.ink }]}>
            {item.label}
          </Text>
        </Pressable>
      ))}
    </ChatSheet>
  ) : null;
  return { show, element };
}

const styles = StyleSheet.create({
  item: { minHeight: 48, flexDirection: "row", alignItems: "center", gap: 12 },
  label: { flex: 1, fontSize: 16 },
});
