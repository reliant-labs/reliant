import { isDevice, modelId } from "expo-device";
import { usePathname, useRouter, type Href } from "expo-router";
import { NativeTabs } from "expo-router/native-tabs";
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { Platform, StyleSheet, View, useWindowDimensions } from "react-native";
import type { TopLevelDestination } from "@reliantlabs/app-core/navigation";
import { isDuoDisplay } from "../lib/chat-layout";
import { usePalette } from "../lib/theme";
import { ShellContext, type Shell, type ShellSession } from "./context";
import { SideRail, SIDE_RAIL } from "./side-rail";
import { isAgentsPath, selectedTab, tabs } from "./tabs";

const android = Platform.OS === "android";
const unsubscribe = () => {};
const subscribe = () => unsubscribe;

/**
 * The four top-level destinations, drawn by the system wherever it can place
 * them: a bottom bar on a phone, the vertical bar on the iPhone Duo. Two
 * postures need a rail instead, because the system only offers a bottom bar
 * there: the Duo's unfolded display held upright, and a wide Android window.
 */
export function TabShell() {
  const c = usePalette();
  const pathname = usePathname();
  const router = useRouter();
  const selected = selectedTab(pathname);
  const { width, height } = useWindowDimensions();
  // False in the web build's pre-rendered page, whose light colors survive
  // hydration: a style set only afterwards takes the system's.
  const hydrated = useSyncExternalStore(
    subscribe,
    () => true,
    () => false,
  );
  // The web build's tabs float over the page, 24 to 64 pt from its top.
  const webBar = Platform.OS === "web" &&
    hydrated && { paddingTop: 72, backgroundColor: c.background };
  const rail = android
    ? width >= 600
    : Platform.OS === "ios" &&
      isDuoDisplay(modelId, isDevice, width, height) &&
      width >= 640 &&
      height > width;
  const agentsPath = useRef("/");
  useEffect(() => {
    if (isAgentsPath(pathname)) agentsPath.current = pathname;
  }, [pathname]);
  const [session, setSession] = useState<ShellSession | null>(null);
  const revealAgents = useCallback(() => router.navigate(agentsPath.current as Href), [router]);
  const select = useCallback(
    (id: TopLevelDestination) => {
      if (id === selected) return;
      if (id === "agents") revealAgents();
      else router.navigate(tabs.find((tab) => tab.id === id)!.path as Href);
    },
    [revealAgents, router, selected],
  );
  const shell = useMemo<Shell>(
    () => ({
      selected,
      agentsVisible: selected === "agents",
      trailingInset: rail && !android ? SIDE_RAIL.inset : 0,
      leadingInset: rail && android ? SIDE_RAIL.androidWidth : 0,
      session,
      publish: setSession,
      revealAgents,
    }),
    [selected, rail, session, revealAgents],
  );
  // The tabs keep one place in the tree in every posture, so folding or
  // rotating between the system bar and a rail never remounts them.
  return (
    <ShellContext.Provider value={shell}>
      <View style={[styles.root, { backgroundColor: c.background }]}>
        {rail && android ? <SideRail selected={selected} onSelect={select} /> : null}
        <View key="tabs" style={[styles.tabs, webBar]}>
          <NativeTabs
            hidden={rail}
            disableHiddenAnimation
            backBehavior="initialRoute"
            // Material otherwise names only the selected tab when there are four.
            labelVisibilityMode="labeled"
            tintColor={c.action}
            // iOS draws its own glass; only Material takes the app's surfaces.
            backgroundColor={android ? c.rail : undefined}
            indicatorColor={android ? c.selected : undefined}
            iconColor={android ? { default: c.quiet, selected: c.action } : undefined}
            labelStyle={
              android ? { default: { color: c.quiet }, selected: { color: c.ink } } : undefined
            }
          >
            {tabs.map((tab) => (
              <NativeTabs.Trigger
                key={tab.id}
                name={tab.route}
                // The bar may show only an icon or a short name.
                accessibilityLabel={tab.title}
                // A second tap on Agents must not close the chat or jump its transcript.
                disablePopToTop={tab.id === "agents"}
                disableScrollToTop={tab.id === "agents"}
                // The workspace lays out its own insets; UIKit must not add more.
                disableAutomaticContentInsets={tab.id === "agents" && !android}
              >
                <NativeTabs.Trigger.Icon sf={tab.sf} md={tab.md} />
                <NativeTabs.Trigger.Label>{tab.tabLabel}</NativeTabs.Trigger.Label>
              </NativeTabs.Trigger>
            ))}
          </NativeTabs>
        </View>
        {rail && !android ? <SideRail selected={selected} onSelect={select} /> : null}
      </View>
    </ShellContext.Provider>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1, flexDirection: "row" },
  tabs: { flex: 1, minWidth: 0 },
});
