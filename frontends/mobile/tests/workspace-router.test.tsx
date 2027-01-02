import { expect, it, jest } from "@jest/globals";
import { router, Stack } from "expo-router";
import { act, renderRouter, testRouter } from "expo-router/testing-library";
import { redirectSystemPath } from "../app/+native-intent";

const mockMount = jest.fn();
const mockUnmount = jest.fn();
const mockPath = jest.fn();
const mockTab = jest.fn();
let mockNavigate: (path: "/" | "/inbox" | "/workflows/runs") => void;
jest.mock("../src/workspace-screen", () => {
  const { useEffect } = jest.requireActual<typeof import("react")>("react");
  const { useShell } =
    jest.requireActual<typeof import("../src/shell/context")>("../src/shell/context");
  return {
    __esModule: true,
    default: function MockWorkspace({
      pathname,
      navigate,
    }: {
      pathname: string;
      navigate: typeof mockNavigate;
    }) {
      mockNavigate = navigate;
      mockPath(pathname);
      mockTab(useShell()?.selected);
      useEffect(() => {
        mockMount();
        return () => {
          mockUnmount();
        };
      }, []);
      return null;
    },
  };
});

// The app's own route files; only the root layout's providers are left out.
const app = {
  appDir: "./app",
  overrides: {
    _layout: () => (
      <Stack>
        <Stack.Screen name="(workspace)" options={{ headerShown: false }} />
      </Stack>
    ),
  },
};

it("mounts the tab shell with no build setting, around one workspace", async () => {
  expect(Object.keys(process.env).filter((key) => key.includes("TAB_SHELL"))).toEqual([]);
  const result = await renderRouter(app, { initialUrl: "/" });
  expect(result.getPathname()).toBe("/");
  // The workspace reads a shell only when the tabs are around it.
  expect(mockTab).toHaveBeenLastCalledWith("agents");
  expect(mockMount).toHaveBeenCalledTimes(1);

  await act(async () => mockNavigate("/inbox"));
  expect(result.getPathname()).toBe("/inbox");
  expect(mockPath).toHaveBeenLastCalledWith("/inbox");
  await testRouter.push("/workflows/runs");
  expect(mockPath).toHaveBeenLastCalledWith("/workflows/runs");
  await testRouter.push("/workflows/runs/chat-1");
  expect(mockPath).toHaveBeenLastCalledWith("/workflows/runs/chat-1");
  await testRouter.back("/workflows/runs");
  await testRouter.push("/c/chat-1");
  expect(mockPath).toHaveBeenLastCalledWith("/c/chat-1");

  // Another tab is not a move within Agents: it keeps its screen.
  for (const tab of ["observe", "insights", "more"] as const) {
    await act(async () => router.navigate(`/${tab}`));
    expect(result.getPathname()).toBe(`/${tab}`);
    expect(mockTab).toHaveBeenLastCalledWith(tab);
    expect(mockPath).toHaveBeenLastCalledWith("/c/chat-1");
  }
  expect(mockMount).toHaveBeenCalledTimes(1);
  expect(mockUnmount).not.toHaveBeenCalled();
});

it("lands a link to Settings on More", async () => {
  mockTab.mockClear();
  const result = await renderRouter(app, { initialUrl: "/settings" });
  expect(result.getPathname()).toBe("/more");
  // Agents is still mounted behind it: it owns the session More shows.
  expect(mockTab).toHaveBeenLastCalledWith("more");
});

it("rewrites only links to Settings", () => {
  const to = (path: string) => redirectSystemPath({ path, initial: false });
  for (const path of [
    "/settings",
    "settings",
    "/settings/billing",
    "/settings?tab=providers",
    "com.reliant.mobile:///settings",
    "com.reliant.mobile://settings",
  ])
    expect([path, to(path)]).toEqual([path, "/more"]);
  for (const path of [
    "/",
    "/c/settings",
    "/settingsx",
    "/more",
    "com.reliant.mobile://auth/oauth/callback?code=settings",
    "com.reliant.mobile:///c/chat-1",
  ])
    expect([path, to(path)]).toEqual([path, path]);
});
