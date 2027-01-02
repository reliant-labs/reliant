import { Stack } from "expo-router";

// The Agents tab needs a native stack of its own for its header and toolbar.
export default function AgentsLayout() {
  return (
    <Stack screenOptions={{ headerShown: false }}>
      <Stack.Screen name="(home)" />
    </Stack>
  );
}
