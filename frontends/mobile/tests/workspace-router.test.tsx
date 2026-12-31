import { expect, it, jest } from "@jest/globals";
import { Stack } from "expo-router";
import { act, renderRouter, testRouter } from "expo-router/testing-library";
import WorkspaceLayout from "../app/(workspace)/_layout";
import ChatsRoute from "../app/(workspace)/index";
import InboxRoute from "../app/(workspace)/inbox";
import RunsRoute from "../app/(workspace)/workflows/runs";
import ChatRoute from "../app/(workspace)/c/[chatId]";
import RunRoute from "../app/(workspace)/workflows/runs/[runId]";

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

it("keeps one workspace mounted while actual Router history changes", async () => {
  const result = await renderRouter(
    {
      _layout: () => (
        <Stack>
          <Stack.Screen name="(workspace)" options={{ headerShown: false }} />
        </Stack>
      ),
      "(workspace)/_layout": WorkspaceLayout,
      "(workspace)/index": ChatsRoute,
      "(workspace)/c/[chatId]": ChatRoute,
      "(workspace)/inbox": InboxRoute,
      "(workspace)/workflows/runs": RunsRoute,
      "(workspace)/workflows/runs/[runId]": RunRoute,
    },
    { initialUrl: "/" },
  );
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
