import { Slot, usePathname, useRouter } from "expo-router";
import { useCallback, useState } from "react";
import { View } from "react-native";
import HomeScreen from "../workspace-screen";
import { useShell } from "./context";
import { isAgentsPath } from "./tabs";

// One screen owns the visible workspace and its native header. The Slot only
// tracks route history; its children never mount another workspace.
export function PersistentWorkspace() {
  const current = usePathname();
  const router = useRouter();
  const tabbed = useShell() !== null;
  // Another tab's pathname is not a move within Agents. Holding the last one
  // keeps the open screen, draft and stream as they were while it is away.
  const own = !tabbed || isAgentsPath(current);
  const [held, setHeld] = useState(own ? current : "/");
  if (own && held !== current) setHeld(current);
  const pathname = own ? current : held;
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
