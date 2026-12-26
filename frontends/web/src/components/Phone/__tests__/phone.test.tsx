// Copyright (c) 2026 Reliant Labs

/** The Phone row and page: what starts a call, in which project, and what each says while the list or the projects are missing. */

import { act, fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { ChatActivity, ChatState } from "../../../gen/reliant/v1/chat_pb";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import type { ProjectSelectorProps } from "../../Projects/ProjectSelector";

const world = vi.hoisted(() => ({
  available: true,
  projects: { projects: [] as { id: string; name: string }[], isLoading: false, error: null as Error | null },
  chats: {} as { data?: unknown; isPending?: boolean; isFetching?: boolean; errorUpdateCount?: number },
  needsYou: 0,
  openChat: undefined as { phoneChat: boolean } | undefined,
  refetch: vi.fn(),
  openCallChat: vi.fn(),
}));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  Link: ({ to, children, ...rest }: { to: string; children: React.ReactNode }) => <a href={to} {...rest}>{children}</a>,
}));
vi.mock("../../Voice/voiceCallRuntime", () => ({}));
vi.mock("../../Voice/microphone", () => ({ fetchMicrophone: vi.fn(), prepareMicrophone: vi.fn() }));
vi.mock("../../Voice/voiceCallStore", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../Voice/voiceCallStore")>()),
  voiceAvailable: () => world.available,
}));
vi.mock("../../Voice/callParts", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../Voice/callParts")>()),
  useOpenCallChat: () => world.openCallChat,
}));
vi.mock("../../../hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/project-queries")>()),
  useProjects: () => world.projects,
}));
vi.mock("../../Layout/sidebar/useShellCurrentProject", () => ({ useShellCurrentProject: () => ({ id: "shop", name: "shop" }) }));
vi.mock("../../../hooks/phone-queries", () => ({
  usePhoneChats: () => ({ isPending: false, isFetching: false, errorUpdateCount: 0, refetch: world.refetch, ...world.chats }),
  usePhoneNeedsYou: () => world.needsYou,
}));
vi.mock("../../../hooks/chat-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/chat-queries")>()),
  useChat: () => ({ data: world.openChat }),
  seedChatDetail: vi.fn(),
}));
vi.mock("../../../hooks/useUpdateStreamConnection", () => ({ useUpdateStreamConnection: vi.fn() }));
vi.mock("../../Mobile/MobileMenuButton", () => ({ MobileMenuButton: () => null }));
vi.mock("../../Projects/ProjectSelector", () => ({
  ProjectSelector: ({ leadItems, onSelect, trigger }: ProjectSelectorProps) => (
    <>
      {trigger({} as never)}
      <button onClick={() => leadItems![0].onSelect()}>pick none</button>
      <button onClick={() => onSelect!({ kind: "project", row: { key: "docs" } } as never)}>pick docs</button>
    </>
  ),
}));

const { MobilePhoneScreen } = await import("../PhonePage");
const { PhoneNavItem } = await import("../PhoneNavItem");
const { phoneTime } = await import("../phoneTime");
const { useVoiceCallStore } = await import("../../Voice/voiceCallStore");
const { initialVoiceState } = await import("../../Voice/voiceSession");
const { useActivityStore } = await import("../../../store/activityStore");
const { resetSessionOwnerForTests, setSessionOwner } = await import("../../../lib/auth/sessionOwner");
const { useActiveOrgStore } = await import("../../../store/activeOrgStore");
const { useVoiceLimitStore } = await import("../../../store/voiceLimitStore");
const { VoiceMicButton } = await import("../../Voice/VoiceMicButton");

const start = vi.fn(async () => undefined);
const SHOP = { id: "shop", name: "shop" };
const DOCS = { id: "docs", name: "docs" };
const chat = (id: string, extra = {}) => ({ id, title: id, projectId: "shop", state: ChatState.IDLE, phoneChat: true, lastActive: "2026-11-20T09:00:00Z", ...extra });

const page = () => render(<SurfaceProvider surface="mobile"><MobilePhoneScreen /></SurfaceProvider>);
const row = (pathname = "/inbox", on: { onOpen?: () => void; onCall?: () => void } = {}) => render(<PhoneNavItem pathname={pathname} onOpen={on.onOpen ?? vi.fn()} onCall={on.onCall} />);

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  resetSessionOwnerForTests();
  setSessionOwner("user-1");
  useActiveOrgStore.setState({ userId: "user-1", effectiveId: "o1" });
  start.mockClear();
  world.refetch.mockClear();
  world.openCallChat.mockClear();
  Object.assign(world, { available: true, projects: { projects: [SHOP, DOCS], isLoading: false, error: null }, chats: { data: { known: true, complete: true, chats: [] } }, needsYou: 0, openChat: undefined });
  useVoiceCallStore.setState({ phase: "idle", voice: initialVoiceState(), chatId: null, start });
});

describe("which project a call is for", () => {
  it("the project the nav shows until one is picked; then the last one picked, for the row too, and in a new tab", () => {
    page();
    expect(screen.getByTestId("phone-project")).toHaveTextContent("shop");
    fireEvent.click(screen.getByText("pick docs"));
    expect(screen.getByTestId("phone-project")).toHaveTextContent("docs");
    row();
    fireEvent.click(screen.getByTestId("nav-phone-call"));
    expect(start).toHaveBeenLastCalledWith({ projectId: "docs", projectName: "docs" });
    sessionStorage.clear();
    fireEvent.click(screen.getByTestId("phone-call"));
    expect(start).toHaveBeenLastCalledWith({ projectId: "docs", projectName: "docs" });
  });

  it("none: says what such a call can't do, and calls without one", () => {
    page();
    expect(screen.queryByText(/can't see your files/)).toBeNull();
    fireEvent.click(screen.getByText("pick none"));
    expect(screen.getByText(/can't see your files/)).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("phone-call"));
    expect(start).toHaveBeenCalledWith({ projectId: null, projectName: null });
  });

  it("a project that is gone is not called in", () => {
    page();
    fireEvent.click(screen.getByText("pick docs"));
    act(() => { world.projects = { projects: [SHOP], isLoading: false, error: null }; });
    row();
    fireEvent.click(screen.getByTestId("nav-phone-call"));
    expect(start).toHaveBeenCalledWith({ projectId: "shop", projectName: "shop" });
  });

  it("waits for the projects; if they can't be read it says so, and still calls without one", () => {
    world.projects = { projects: [], isLoading: true, error: null };
    const view = page();
    expect(screen.getByTestId("phone-call")).toBeDisabled();
    expect(screen.getByTestId("phone-project")).toBeDisabled();
    view.unmount();
    world.projects = { projects: [], isLoading: false, error: new Error("offline") };
    page();
    expect(screen.getByTestId("phone-call")).toBeDisabled();
    expect(screen.getByText(/Couldn't load your projects/)).toBeInTheDocument();
    fireEvent.click(screen.getByText("pick none"));
    fireEvent.click(screen.getByTestId("phone-call"));
    expect(start).toHaveBeenCalledWith({ projectId: null, projectName: null });
  });
});

describe("the page", () => {
  it("opening it calls nobody", () => {
    page();
    expect(start).not.toHaveBeenCalled();
    expect(screen.getByText(/No phone chats yet/)).toBeInTheDocument();
  });

  it("lists the calls with their project and what they need; archived ones are left out", () => {
    useActivityStore.setState({ activities: new Map([["needs", ChatActivity.AWAITING_INPUT], ["busy", ChatActivity.RUNNING]]) });
    world.chats = { data: { known: true, complete: true, chats: [chat("needs"), chat("busy"), chat("fees", { generalChat: true, projectId: "" }), chat("old", { state: ChatState.ARCHIVED })] } };
    page();
    const rows = screen.getByTestId("phone-chats").querySelectorAll("li");
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent(/needs.*shop.*Needs you/);
    expect(rows[1]).toHaveTextContent(/busy.*shop.*Running/);
    expect(rows[2]).toHaveTextContent(/fees.*No project/);
    expect(rows[0].querySelector("a")).toHaveAttribute("href", "/m/chats/needs");
  });

  it.each([
    ["loading", { data: undefined, isPending: true }, null],
    ["failed", { data: undefined, errorUpdateCount: 1 }, /Couldn't load your phone chats/],
    ["failed and asked for again", { data: undefined, errorUpdateCount: 1, isPending: true, isFetching: true }, /Couldn't load your phone chats/],
    ["of an older server", { data: { known: false, chats: [] } }, /doesn't list phone chats on their own yet/],
  ])("a list that is %s never reads as no calls, and calling still works", (_what, chats, says) => {
    world.chats = chats;
    page();
    expect(screen.queryByText(/No phone chats yet/)).toBeNull();
    if (says) expect(screen.getByText(says)).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("phone-call"));
    expect(start).toHaveBeenCalledTimes(1);
  });

  it("says when the list is not all of them", () => {
    world.chats = { data: { known: true, complete: false, chats: [chat("fees")] } };
    page();
    expect(screen.getByText(/Older phone chats aren't listed here/)).toBeInTheDocument();
  });

  it("a list that is there stays when reading it again fails", () => {
    world.chats = { data: { known: true, complete: true, chats: [chat("fees")] }, errorUpdateCount: 1 };
    page();
    expect(screen.getByTestId("phone-chats")).toHaveTextContent("fees");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("during a call it goes back to it, and offers no project", () => {
    useVoiceCallStore.setState({ phase: "live", chatId: "c1" });
    page();
    expect(screen.queryByTestId("phone-project")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Return to the call" }));
    expect(world.openCallChat).toHaveBeenCalledTimes(1);
    expect(start).not.toHaveBeenCalled();
  });

  it("with no control plane there is nothing to call", () => {
    world.available = false;
    page();
    expect(screen.queryByTestId("phone-call")).toBeNull();
    row();
    expect(screen.queryByTestId("nav-phone")).toBeNull();
  });
});

describe("the row", () => {
  it("opens the page without calling; its button calls without opening the page", () => {
    const onOpen = vi.fn();
    const onCall = vi.fn();
    row("/inbox", { onOpen, onCall });
    fireEvent.click(screen.getByTestId("nav-phone"));
    expect(onOpen).toHaveBeenCalledWith("/phone");
    expect(start).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Start a call" }));
    expect(start).toHaveBeenCalledTimes(1);
    expect(onCall).toHaveBeenCalledTimes(1);
    expect(onOpen).toHaveBeenCalledTimes(1);
  });

  it("during a call it shows the time in place of the button", () => {
    vi.useFakeTimers({ now: Date.UTC(2026, 10, 20, 9) });
    onTestFinished(() => void vi.useRealTimers());
    useVoiceCallStore.setState({ phase: "starting" });
    row();
    expect(screen.getByTestId("nav-phone-on-call")).toHaveTextContent("Calling");
    act(() => useVoiceCallStore.setState({ phase: "live", voice: { ...initialVoiceState(), status: "live", liveAt: Date.now() - 42_000 } }));
    expect(screen.getByTestId("nav-phone-on-call")).toHaveTextContent("0:42");
    expect(screen.queryByTestId("nav-phone-call")).toBeNull();
  });

  it("says when a phone chat needs the person", () => {
    world.needsYou = 1;
    row();
    expect(screen.getByRole("img", { name: "A phone chat needs you" })).toBeInTheDocument();
  });

  it("is lit on the page and in a phone chat, not in another chat", () => {
    const lit = (pathname: string) => {
      const view = row(pathname);
      const current = screen.getByTestId("nav-phone").getAttribute("aria-current");
      view.unmount();
      return current;
    };
    expect(lit("/phone")).toBe("page");
    world.openChat = { phoneChat: true };
    expect(lit("/c/c1")).toBe("page");
    world.openChat = { phoneChat: false };
    expect(lit("/c/c1")).toBeNull();
  });
});

it("phoneTime: a time today, then the day, then the date", () => {
  const now = new Date(2026, 10, 20, 9, 0);
  const at = (...d: [number, number, number, number]) => phoneTime(new Date(...d).toISOString(), now);
  expect(at(2026, 10, 20, 8)).toMatch(/8:00/);
  expect(at(2026, 10, 19, 23)).toBe("Yesterday");
  expect(at(2026, 10, 16, 1)).toBe("Monday");
  expect(at(2026, 10, 12, 1)).toBe("Nov 12");
  expect(at(2025, 10, 12, 1)).toBe("Nov 12, 2025");
  expect(phoneTime("", now)).toBe("");
});

describe("when the server says this person is not offered voice", () => {
  it("has no row and no call-again button, and the page says why", () => {
    useVoiceLimitStore.setState({ reason: "Voice is not included" });
    onTestFinished(() => useVoiceLimitStore.setState({ reason: "" }));
    world.openChat = { phoneChat: true };
    row();
    render(<VoiceMicButton chatId="c1" />);
    page();
    expect(screen.queryByTestId("nav-phone")).toBeNull();
    expect(screen.queryByTestId("voice-mic-button")).toBeNull();
    expect(screen.queryByTestId("phone-call")).toBeNull();
    expect(screen.getByText("Voice is not included")).toBeInTheDocument();
  });
});
