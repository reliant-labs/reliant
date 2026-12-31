import { Slot, usePathname, useRouter } from "expo-router";
import { useCallback } from "react";
import { View } from "react-native";
import HomeScreen from "../../src/workspace-screen";

// One root Stack screen owns the visible shell and its native header. The Slot
// only tracks route history; its children never mount another workspace.
export default function WorkspaceLayout() {
  const pathname = usePathname();
  const router = useRouter();
  const navigate = useCallback(
    (path: "/" | "/inbox" | "/workflows/runs" | `/workflows/runs/${string}` | `/c/${string}`) => {
      router.push(path);
    },
    [router],
  );
  const replace = useCallback((path: "/") => router.replace(path), [router]);
  return (
    <>
      <HomeScreen pathname={pathname} navigate={navigate} replace={replace} />
      <View style={{ display: "none" }}>
        <Slot />
      </View>
    </>
  );
}
