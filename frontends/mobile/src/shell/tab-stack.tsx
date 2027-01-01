import { isDevice, modelId } from "expo-device";
import { Redirect, Stack } from "expo-router";
import type { TopLevelDestination } from "@reliantlabs/app-core/navigation";
import { Platform, useWindowDimensions } from "react-native";
import { isDuoDisplay } from "../lib/chat-layout";
import { usePalette } from "../lib/theme";
import { TAB_SHELL } from "./flag";
import { tabs } from "./tabs";

/** The native stack and header of one non-Agents tab. */
export function TabStack({ id }: { id: TopLevelDestination }) {
  const c = usePalette();
  const { width, height } = useWindowDimensions();
  // A large title goes under the bar, which is empty on these tabs. The Duo has
  // its status beside the screen, so nothing is above the title there.
  const largeTitle = Platform.OS === "ios" && isDuoDisplay(modelId, isDevice, width, height);
  if (!TAB_SHELL) return <Redirect href="/" />;
  return (
    <Stack
      screenOptions={{
        headerTintColor: c.action,
        headerTitleStyle: { color: c.ink },
        headerLargeTitle: largeTitle,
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
