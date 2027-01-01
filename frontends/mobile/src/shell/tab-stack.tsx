import { Redirect, Stack } from "expo-router";
import type { TopLevelDestination } from "@reliantlabs/app-core/navigation";
import { Platform } from "react-native";
import { usePalette } from "../lib/theme";
import { TAB_SHELL } from "./flag";
import { tabs } from "./tabs";

/** The native stack and header of one non-Agents tab. */
export function TabStack({ id }: { id: TopLevelDestination }) {
  const c = usePalette();
  if (!TAB_SHELL) return <Redirect href="/" />;
  return (
    <Stack
      screenOptions={{
        headerTintColor: c.action,
        headerTitleStyle: { color: c.ink },
        headerLargeTitle: Platform.OS === "ios",
        headerLargeTitleStyle: { color: c.ink },
        headerShadowVisible: false,
        // iOS 26+ draws the bar's own material; an opaque color would cover it.
        headerStyle: Platform.OS === "ios" ? undefined : { backgroundColor: c.background },
        headerTransparent: Platform.OS === "ios",
        contentStyle: { backgroundColor: c.background },
      }}
    >
      <Stack.Screen name="index" options={{ title: tabs.find((tab) => tab.id === id)?.title }} />
    </Stack>
  );
}
