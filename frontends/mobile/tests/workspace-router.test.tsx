import { expect, it, jest } from "@jest/globals";
import { Stack } from "expo-router";
import { act, renderRouter, testRouter } from "expo-router/testing-library";
import WorkspaceLayout from "../app/(workspace)/_layout";
import AgentsLayout from "../app/(workspace)/(agents)/_layout";
import AgentsHomeLayout from "../app/(workspace)/(agents)/(home)/_layout";
import ChatsRoute from "../app/(workspace)/(agents)/(home)/index";
import InboxRoute from "../app/(workspace)/(agents)/(home)/inbox";
import RunsRoute from "../app/(workspace)/(agents)/(home)/workflows/runs";
import ChatRoute from "../app/(workspace)/(agents)/(home)/c/[chatId]";
import RunRoute from "../app/(workspace)/(agents)/(home)/workflows/runs/[runId]";
import ObserveLayout from "../app/(workspace)/observe/_layout";
import ObserveRoute from "../app/(workspace)/observe/index";

const mockMount = jest.fn();
const mockUnmount = jest.fn();
const mockPath = jest.fn();
let mockNavigate: (path: "/" | "/inbox" | "/workflows/runs") => void;
jest.mock("../src/workspace-screen", () => {
  const { useEffect } = jest.requireActual<typeof import("react")>("react");
  return {
    __esModule: true,
    default: ({ pathname, navigate }: { pathname: string; navigate: typeof mockNavigate }) => {
      mockNavigate = navigate;
      mockPath(pathname);
      // eslint-disable-next-line react-hooks/rules-of-hooks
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

// The files as Expo Router finds them, with the tab shell off.
const routes = {
  _layout: () => (
    <Stack>
      <Stack.Screen name="(workspace)" options={{ headerShown: false }} />
    </Stack>
  ),
  "(workspace)/_layout": WorkspaceLayout,
  "(workspace)/(agents)/_layout": AgentsLayout,
  "(workspace)/(agents)/(home)/_layout": AgentsHomeLayout,
  "(workspace)/(agents)/(home)/index": ChatsRoute,
  "(workspace)/(agents)/(home)/c/[chatId]": ChatRoute,
  "(workspace)/(agents)/(home)/inbox": InboxRoute,
  "(workspace)/(agents)/(home)/workflows/runs": RunsRoute,
  "(workspace)/(agents)/(home)/workflows/runs/[runId]": RunRoute,
  "(workspace)/observe/_layout": ObserveLayout,
  "(workspace)/observe/index": ObserveRoute,
};

it("keeps one workspace mounted while actual Router history changes", async () => {
  const result = await renderRouter(routes, { initialUrl: "/" });
  expect(result.getPathname()).toBe("/");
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
  await testRouter.back("/workflows/runs");
  await testRouter.back("/inbox");
  await testRouter.back("/");
  expect(mockPath).toHaveBeenLastCalledWith("/");
  expect(mockMount).toHaveBeenCalledTimes(1);
  expect(mockUnmount).not.toHaveBeenCalled();
});

it("sends a tab's link home when the shell is off", async () => {
  const result = await renderRouter(routes, { initialUrl: "/observe" });
  expect(result.getPathname()).toBe("/");
});
