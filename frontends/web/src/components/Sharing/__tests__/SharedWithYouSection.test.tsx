/**
 * "Shared with you": the chats the person was invited to, over the real query
 * and a mock server: whose each is and whether they can reply, nothing at all
 * when there are none, and nothing (no error) for a server without the rpc.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ChatAccessLevel } from "@/gen/reliant/v1/chat_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

const mocks = vi.hoisted(() => ({ openSharedChat: vi.fn() }));

vi.mock("@/services/controlPlane/config", async (actual) => ({ ...(await actual<object>()), hasControlPlane: true }));
vi.mock("@/hooks/useOrgs", () => ({
  useActiveOrg: () => ({ activeOrgId: "acme", active: { id: "acme", name: "Acme" }, orgs: [] }),
}));
vi.mock("@/hooks/sharing-queries", () => ({ useOrgMemberNames: () => new Map([["dana", "Dana"]]) }));
vi.mock("@/store/openChat", () => ({ openSharedChat: mocks.openSharedChat }));

const { SharedWithYouSection } = await import("../SharedWithYouSection");

const invited = (id: string, title: string, accessLevel: ChatAccessLevel, userId = "dana") => ({
  id,
  title,
  userId,
  viewerAccess: true,
  accessLevel,
});

function show(answer: () => unknown) {
  const asked = vi.fn((_request: unknown) => answer());
  setTransport(mockTransport({ "SharingService.ListChatsGrantedToMe": asked }));
  const client = new QueryClient();
  const view = render(
    <QueryClientProvider client={client}>
      <SharedWithYouSection activeChatId={null} />
    </QueryClientProvider>,
  );
  return { ...view, asked, client };
}

beforeEach(() => vi.clearAllMocks());
afterEach(() => setTransport(null));

describe("SharedWithYouSection", () => {
  it("lists the chats with whose each is and whether the person can reply", async () => {
    const { asked } = show(() => ({
      chats: [
        invited("c1", "Reply here", ChatAccessLevel.REPLY),
        invited("c2", "Only read this", ChatAccessLevel.VIEW),
        invited("c3", "Manage this", ChatAccessLevel.MANAGE, "someone-left"),
      ],
    }));
    expect(await screen.findByRole("region", { name: "Shared with you" })).toBeInTheDocument();
    expect(screen.getByTestId("shared-chat-c1")).toHaveTextContent("Shared by Dana · Can reply");
    expect(screen.getByTestId("shared-chat-c2")).toHaveTextContent("Shared by Dana · Read only");
    expect(screen.getByTestId("shared-chat-c3")).toHaveTextContent("Shared by a member · Can reply");
    expect(asked).toHaveBeenCalledWith(expect.objectContaining({ orgId: "acme" }));

    fireEvent.click(screen.getByTestId("shared-chat-c1"));
    expect(mocks.openSharedChat).toHaveBeenCalledWith(expect.objectContaining({ id: "c1" }));
  });

  it("shows nothing when there are none", async () => {
    const { container, asked, client } = show(() => ({ chats: [] }));
    await waitFor(() => expect(asked).toHaveBeenCalled());
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(container).toBeEmptyDOMElement();
  });

  it("shows nothing, and asks once, for a server without the rpc", async () => {
    const { container, asked, client } = show(() => {
      throw new ConnectError("not implemented", Code.Unimplemented);
    });
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(asked).toHaveBeenCalledTimes(1);
    expect(container).toBeEmptyDOMElement();
  });
});
