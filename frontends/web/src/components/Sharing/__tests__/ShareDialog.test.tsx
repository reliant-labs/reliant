/**
 * The Share dialog. A project says who can open it (only its owner, or the
 * org), with the stored choice ticked; a chat is the owner's share toggle.
 * Both say what members will and will not see before sharing, and show a
 * refusal in words.
 */

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ResourceVisibility } from "@/gen/reliant/v1/common_pb";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({ chat: undefined as Record<string, unknown> | undefined }));
const mocks = vi.hoisted(() => ({
  share: vi.fn(async () => ({})),
  unshare: vi.fn(async () => ({})),
  shareChat: vi.fn(async () => ({})),
  unshareChat: vi.fn(async () => ({})),
  toastSuccess: vi.fn(),
}));

vi.mock("@/hooks/chat-queries", () => ({ useChat: () => ({ data: state.chat }) }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ orgs: [{ id: "acme", name: "Acme", role: "member" }] }) }));
vi.mock("@/hooks/sharing-queries", () => ({
  useSetProjectShared: () => ({ share: mocks.share, unshare: mocks.unshare, isPending: false }),
  useSetChatShared: () => ({ share: mocks.shareChat, unshare: mocks.unshareChat, isPending: false }),
}));
vi.mock("@/lib/toast-manager", () => ({
  toast: { success: mocks.toastSuccess, error: vi.fn(), info: vi.fn(), notify: vi.fn() },
}));

const { ShareDialog, SHARED_CHAT_SEES, SHARED_CHAT_DOES_NOT_SEE } = await import("../ShareDialog");
const { PROJECT_APPS_NOTE, SHARED_PROJECT_SEES, SHARED_PROJECT_DOES_NOT_SEE } = await import("../ProjectDisclosure");

function project(over: Partial<Project> = {}): Project {
  return {
    id: "p1",
    name: "shop",
    path: "/home/me/shop",
    is_git_repo: true,
    is_forge: false,
    last_active: "2026-01-01T00:00:00Z",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    org_id: "acme",
    ...over,
  };
}

const showProject = (over: Partial<Project> = {}, onClose: () => void = vi.fn()) =>
  render(<ShareDialog target={{ type: "project", project: project(over) }} onClose={onClose} />);
const showChat = (onClose: () => void = vi.fn()) => render(<ShareDialog target={{ type: "chat", chatId: "c1" }} onClose={onClose} />);
const onlyYou = () => screen.getByRole("radio", { name: /Only you/ });
const everyone = () => screen.getByRole("radio", { name: /Everyone in Acme/ });
const confirm = () => screen.getByTestId("share-project-confirm");

beforeEach(() => {
  vi.clearAllMocks();
  state.chat = { id: "c1", orgId: "acme", visibility: ResourceVisibility.PRIVATE };
});

describe("sharing a project", () => {
  it("asks who can open it, with what is stored ticked and nothing to save", () => {
    showProject();
    expect(screen.getByRole("dialog", { name: "Share shop" })).toHaveTextContent("Who can open this project");
    expect(onlyYou()).toBeChecked();
    expect(everyone()).not.toBeChecked();
    expect(confirm()).toBeDisabled();
    // Nothing is disclosed until sharing is chosen.
    expect(screen.queryByText("Members can see")).toBeNull();
    expect(screen.getByText(PROJECT_APPS_NOTE)).toBeInTheDocument();
  });

  it("discloses what members will and will not see, then shares", async () => {
    const onClose = vi.fn();
    showProject({}, onClose);
    fireEvent.click(everyone());
    for (const item of [...SHARED_PROJECT_SEES, ...SHARED_PROJECT_DOES_NOT_SEE]) {
      expect(screen.getByText(item)).toBeInTheDocument();
    }
    // Sharing the project shares none of its chats.
    expect(screen.getByText("Any chat in it you have not shared")).toBeInTheDocument();
    expect(screen.getByText(/Sharing the project shares none of its chats/)).toBeInTheDocument();
    expect(screen.getByText("Its team memory, never your personal facts")).toBeInTheDocument();
    expect(mocks.share).not.toHaveBeenCalled();
    expect(confirm()).toHaveTextContent("Share with Acme");
    fireEvent.click(confirm());
    await waitFor(() => expect(mocks.share).toHaveBeenCalledWith("p1"));
    expect(mocks.unshare).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
    expect(mocks.toastSuccess).toHaveBeenCalledWith("Shared with Acme");
  });

  it("stops sharing a shared project, saying what members lose", async () => {
    showProject({ visibility: "org" });
    expect(everyone()).toBeChecked();
    expect(confirm()).toBeDisabled();
    fireEvent.click(onlyYou());
    expect(screen.getByRole("dialog")).toHaveTextContent("Members of Acme will no longer see this project or its team memory.");
    expect(screen.queryByText(SHARED_PROJECT_SEES[0])).not.toBeInTheDocument();
    expect(confirm()).toHaveTextContent("Stop sharing");
    fireEvent.click(confirm());
    await waitFor(() => expect(mocks.unshare).toHaveBeenCalledWith("p1"));
    expect(mocks.share).not.toHaveBeenCalled();
  });

  it("offers no choice of people and calls nothing private about its apps", () => {
    showProject();
    expect(screen.getAllByRole("radio")).toHaveLength(2);
    expect(screen.getByRole("dialog").textContent).not.toMatch(/people you choose|private app/i);
  });

  it.each([
    ["no_org", Code.FailedPrecondition, "belongs to no organization"],
    ["owner_only", Code.PermissionDenied, "Only its owner can share it"],
    ["person_required", Code.PermissionDenied, "Sign in to the Reliant app"],
  ])("shows a %s refusal in words and stays open", async (reason, code, words) => {
    mocks.share.mockRejectedValueOnce(new ConnectError("server prose", code, { "x-forge-error-reason": reason }));
    const onClose = vi.fn();
    showProject({}, onClose);
    fireEvent.click(everyone());
    fireEvent.click(confirm());
    expect(await screen.findByRole("alert")).toHaveTextContent(words);
    expect(onClose).not.toHaveBeenCalled();
  });

  it("shows the server's words for a refusal it has no sentence for", async () => {
    mocks.share.mockRejectedValueOnce(new ConnectError("could not verify organization membership; try again", Code.Unavailable));
    showProject();
    fireEvent.click(everyone());
    fireEvent.click(confirm());
    expect(await screen.findByRole("alert")).toHaveTextContent("could not verify organization membership; try again");
  });
});

describe("sharing a chat", () => {
  it("discloses what members will and will not see, then shares", async () => {
    const onClose = vi.fn();
    showChat(onClose);
    expect(screen.getByText("Share with Acme", { selector: "h2, h3, [id]" })).toBeInTheDocument();
    for (const item of [...SHARED_CHAT_SEES, ...SHARED_CHAT_DOES_NOT_SEE]) {
      expect(screen.getByText(item)).toBeInTheDocument();
    }
    expect(screen.getByText(/Tool results: file contents and command output/)).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("share-chat-confirm"));
    await waitFor(() => expect(mocks.shareChat).toHaveBeenCalledWith("c1"));
    expect(mocks.unshareChat).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
    expect(mocks.toastSuccess).toHaveBeenCalledWith("Shared with Acme");
  });

  it("stops sharing a shared chat", async () => {
    state.chat = { id: "c1", orgId: "acme", visibility: ResourceVisibility.ORG };
    showChat();
    expect(screen.queryByText(SHARED_CHAT_SEES[0])).not.toBeInTheDocument();
    expect(screen.getByTestId("share-chat-confirm")).toHaveTextContent("Stop sharing");
    fireEvent.click(screen.getByTestId("share-chat-confirm"));
    await waitFor(() => expect(mocks.unshareChat).toHaveBeenCalledWith("c1"));
    expect(mocks.shareChat).not.toHaveBeenCalled();
  });

  it("shows a refusal in place and stays open", async () => {
    mocks.shareChat.mockRejectedValueOnce(new Error("sharing needs a session in the app"));
    const onClose = vi.fn();
    showChat(onClose);
    fireEvent.click(screen.getByTestId("share-chat-confirm"));
    expect(await screen.findByRole("alert")).toHaveTextContent("sharing needs a session in the app");
    expect(onClose).not.toHaveBeenCalled();
  });
});
