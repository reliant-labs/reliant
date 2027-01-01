import { Slot, Stack } from "expo-router";
import { TAB_SHELL } from "../../../src/shell/flag";

// The Agents tab needs a native stack of its own for its header and toolbar.
export default function AgentsLayout() {
  if (!TAB_SHELL) return <Slot />;
  return (
    <Stack screenOptions={{ headerShown: false }}>
      <Stack.Screen name="(home)" />
    </Stack>
  );
}
