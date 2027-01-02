import { DarkTheme, DefaultTheme, Stack, ThemeProvider, useRouter, useSegments } from "expo-router";
import { useColorScheme } from "react-native";
import { StatusBar } from "expo-status-bar";
import { QueryClientProvider } from "@tanstack/react-query";
import { queryClient } from "../src/lib/query-client";
import { EventBusProvider } from "../src/lib/event-context";
import { AuthContextProvider } from "../src/lib/auth/context";
import { guardDecision } from "../src/lib/auth/guard";
import { useAuth } from "../src/lib/auth/use-auth";

import { setupQueryLifecycle } from "../src/lib/query-lifecycle";
import { initNativeTelemetry } from "../src/lib/telemetry";
import { startNotificationRouting } from "../src/lib/notification-routing";
import { usePalette } from "../src/lib/theme";
import { useEffect } from "react";

// Dev only: forward console output and uncaught errors to Metro, which prints
// them as `[browser:<level>]` lines into .forge/logs/<env>/frontend_<name>.log.
// A require inside `if (__DEV__)` is dropped from production bundles, so the
// forwarder is not even included there. Delete the next two lines to turn it off.
// eslint-disable-next-line @typescript-eslint/no-require-imports -- the require is what keeps this out of production bundles
if (__DEV__) require("../src/lib/devlog").installNativeDevLogging();
// Installs after devlog so both global error handlers run.
initNativeTelemetry();

// Sign-in is native: the login broker's handoff in the system browser, and an
// opaque bearer session in secure storage (src/lib/auth). The transport reads
// that session on every request (src/lib/connect), so nothing is wired here.

// Sends a signed-out person to /sign-in and a signed-in one away from it.
function AuthGate() {
  const { isLoading, isAuthenticated } = useAuth();
  const segments = useSegments();
  const router = useRouter();
  const decision = guardDecision(segments, { isLoading, isAuthenticated });
  useEffect(() => {
    if (decision === "to-sign-in") router.replace("/sign-in");
    else if (decision === "to-home") router.replace("/");
  }, [decision, router]);
  return null;
}

// Without a theme the router draws every native header and its buttons light,
// whatever the system appearance is.
function useNavigationTheme() {
  const c = usePalette();
  const base = useColorScheme() === "dark" ? DarkTheme : DefaultTheme;
  return {
    ...base,
    colors: {
      ...base.colors,
      primary: c.action,
      background: c.background,
      card: c.background,
      text: c.ink,
      border: c.border,
    },
  };
}

export default function RootLayout() {
  const isDev = process.env.NODE_ENV === "development";
  const theme = useNavigationTheme();
  // AppState -> focusManager, network state -> onlineManager (see query-lifecycle).
  useEffect(() => setupQueryLifecycle(queryClient), []);
  useEffect(() => startNotificationRouting(), []);

  return (
    <QueryClientProvider client={queryClient}>
      <EventBusProvider devMode={isDev}>
        <AuthContextProvider>
          <AuthGate />
          <ThemeProvider value={theme}>
            <Stack>
              <Stack.Screen
                name="sign-in"
                options={{ headerShown: false, statusBarStyle: "light" }}
              />

              <Stack.Screen name="(workspace)" options={{ headerShown: false }} />
            </Stack>
          </ThemeProvider>
          <StatusBar style="auto" />
        </AuthContextProvider>
      </EventBusProvider>
    </QueryClientProvider>
  );
}
