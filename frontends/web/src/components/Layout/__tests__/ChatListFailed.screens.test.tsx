/**
 * Every place that lists chats says when the list could not be read, with a
 * Retry, instead of saying there are no chats.
 */
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  Link: ({ children }: { children?: ReactNode }) => <a href="/x">{children}</a>,
  useNavigate: () => vi.fn(),
  useParams: () => ({}),
  useSearch: () => ({ projects: "p1" }),
  useRouterState: () => "/m/chats",
}));

import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport } from "@/lib/test-utils";
import { SurfaceProvider } from "@/lib/surfaceContext";
import type { Project } from "@/store/projectStore";

import { MobileChatList } from "../../Mobile/MobileChatList";
import { MobileChatSearchTab } from "../../Mobile/MobileChatSearchTab";
import { MobileNavChatList } from "../../Mobile/MobileNavChatList";
import { ProjectChats } from "../../Projects/ProjectChats";
import { CurrentProjectDetails } from "../../Settings/projects/CurrentProjectDetails";

let down: boolean;

beforeEach(() => {
  down = true;
  setTransport(
    mockTransport({
      "ChatService.ListChats": () => {
        // A refusal has no quick retries, so the screen fails at once.
        if (down) throw new ConnectError("no", Code.PermissionDenied);
        return { chats: [], mainWorktrees: [] };
      },
    }),
  );
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  setTransport(null);
});

const project = { id: "p1", name: "shop", path: "/shop" } as Project;

describe("a chat list that could not be read", () => {
  it.each([
    ["the phone's chat list", <MobileChatList key="a" />, "No chats yet"],
    ["the phone's menu", <MobileNavChatList key="b" place="fill" depth={0} onOpen={vi.fn()} />, "No chats yet"],
    ["the phone's search", <MobileChatSearchTab key="c" query="" />, "No recent chats"],
    ["a project's page", <ProjectChats key="d" projectId="p1" name="shop" />, "No chats in shop yet."],
    ["a project's settings", <CurrentProjectDetails key="e" project={project} />, "No chats in this project yet."],
  ])("%s says so, and Retry reads it again", async (_name, element, emptyText) => {
    render(
      <SurfaceProvider surface="mobile">
        <QueryClientProvider client={queryClient}>{element}</QueryClientProvider>
      </SurfaceProvider>,
    );
    expect(await screen.findByText("Couldn't load your chats")).toBeInTheDocument();
    expect(screen.queryByText(emptyText)).not.toBeInTheDocument();

    down = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText(emptyText)).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("Couldn't load your chats")).not.toBeInTheDocument());
  });
});
