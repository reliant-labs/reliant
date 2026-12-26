/**
 * In a browser on the hosted service the panel leads with the desktop app,
 * which connects its computer by itself after sign-in: download, open, sign in,
 * then a wait that turns into success. The command line is folded under it.
 * These pin who gets that path, the fold's default, the wait's polling (nothing
 * pushes the new machine in outside the app shell) and add mode.
 */
import { act, fireEvent, screen } from "@testing-library/react";
import { renderWithQuery as render } from "@/test/renderWithQuery";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";

const registry = vi.hoisted(() => ({
  daemons: [] as unknown[],
  loading: false,
  answered: true,
  refresh: vi.fn(),
}));
vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({
    daemons: registry.daemons as DaemonInfo[],
    activeDaemon: (registry.daemons as DaemonInfo[]).find((d) => d.status === DaemonStatus.ACTIVE),
    loading: registry.loading,
    answered: registry.answered,
    unreachable: false,
    refresh: registry.refresh,
  }),
}));
vi.mock("@/lib/event-context", () => ({ useEventBus: () => ({ emit: vi.fn() }) }));
vi.mock("@/lib/constants", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/constants")>()),
  getControlPlaneURL: () => "https://cp.example.test",
}));
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.example.test", hasControlPlane: true }));

const orgs = vi.hoisted(() => ({
  list: [] as { id: string; name: string }[],
  activeId: "org-a",
}));
vi.mock("@/hooks/useOrgs", () => ({
  useActiveOrg: () => ({
    orgs: orgs.list,
    active: orgs.list.find((o) => o.id === orgs.activeId) ?? null,
    defaultOrgId: "org-a",
  }),
  useMyOrgs: () => ({ data: { orgs: orgs.list, defaultOrgId: "org-a" }, isLoading: false, error: null, refetch: vi.fn() }),
}));

import { useAuthStore } from "@/store/authStore";
import { setRuntimeConfig } from "@/test/runtimeConfig";
import { expectEveryCommandCopyable } from "@/test/commandBlocks";
import { CONNECT_WAIT_PERSON_MS } from "@/components/OnboardingFlow/ConnectWait";
import {
  APPROVED_MACHINE_POLL_MS,
  DESKTOP_WAIT_POLL_FOR_MS,
  PairMachinePanel,
} from "../PairMachinePanel";

const setPlatform = (platform: string) =>
  Object.defineProperty(navigator, "platform", { value: platform, configurable: true });
const setVisibility = (state: "visible" | "hidden") => {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  document.dispatchEvent(new Event("visibilitychange"));
};
const setUserAgentData = (value: unknown) =>
  Object.defineProperty(navigator, "userAgentData", { value, configurable: true });

const signIn = (extra: Record<string, unknown> = {}) =>
  useAuthStore.setState({ user: { id: "alice", email: "alice@example.com", ...extra } as never });

const laptop = { daemonId: "d-1", name: "laptop", status: DaemonStatus.ACTIVE };
const buildBox = { daemonId: "d-2", name: "build-box", status: DaemonStatus.ACTIVE };

const app = () => screen.queryByRole("region", { name: "Connect with the desktop app" });
const fold = () => screen.getByTestId("pair-command-line");
const tick = async (ms: number) => {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
};

beforeEach(() => {
  setRuntimeConfig({ CLI_DEFAULTS_BAKED: "true" });
  signIn();
  setPlatform("Win32");
  registry.daemons = [];
  registry.loading = false;
  registry.answered = true;
  orgs.list = [];
  orgs.activeId = "org-a";
  (window as { electronAPI?: unknown }).electronAPI = undefined;
});

afterEach(() => {
  vi.useRealTimers();
  vi.clearAllMocks();
  setVisibility("visible");
  setUserAgentData(undefined);
});

describe("the desktop path", () => {
  it("leads with one download, then open it and sign in with this account", () => {
    render(<PairMachinePanel mode="bootstrap" />);
    const steps = app()!;
    expect(steps).toHaveTextContent(/No terminal and no code/);
    expect(steps).toHaveTextContent(/1Download the app/);
    expect(steps).toHaveTextContent(/2Open it/);
    expect(steps).toHaveTextContent(/3Sign in with this same account/);
    expect(steps).toHaveTextContent("You are signed in here as alice@example.com.");
    expect(screen.getAllByRole("link", { name: /^Download for/ })[0]).toBeVisible();
    expect(steps).toHaveTextContent(/Waiting for your computer…/);
  });

  it("folds the command line under it, working as before", () => {
    const { container } = render(<PairMachinePanel />);
    expect(fold()).not.toHaveAttribute("open");
    expect(screen.getByLabelText("Pairing code")).not.toBeVisible();
    fireEvent.click(screen.getByText("Use the command line instead (servers, SSH)"));
    expect(fold()).toHaveAttribute("open");
    expect(screen.getByLabelText("Pairing code")).toBeVisible();
    expect(fold()).toHaveTextContent(/1Install the reliant command/);
    expect(fold()).toHaveTextContent(/2Run the command/);
    expect(fold()).toHaveTextContent(/3Enter pairing code/);
    expectEveryCommandCopyable(container);
  });

  it("opens the fold for a code the CLI's link carried", () => {
    render(<PairMachinePanel initialCode="bdfg-hjkl" />);
    expect(fold()).toHaveAttribute("open");
    expect(screen.getByLabelText("Pairing code")).toHaveValue("BDFG-HJKL");
  });

  it.each([
    ["inside the desktop app", () => ((window as { electronAPI?: unknown }).electronAPI = {})],
    ["on a deployment the released app cannot reach", () => setRuntimeConfig({})],
    ["for a guest, who has no account to sign the app in with", () => signIn({ is_anonymous: true })],
  ])("is not offered %s: the command line is the panel", (_, arrange) => {
    arrange();
    render(<PairMachinePanel mode="bootstrap" />);
    expect(app()).toBeNull();
    expect(screen.queryByTestId("pair-command-line")).toBeNull();
    expect(screen.getByLabelText("Pairing code")).toBeVisible();
  });

  it("offers both Mac builds, and how to tell, when the browser does not say which chip", () => {
    setPlatform("MacIntel");
    render(<PairMachinePanel />);
    expect(screen.getByRole("link", { name: "Download for Mac (Apple Silicon)" })).toBeVisible();
    expect(screen.getByRole("link", { name: "Download for Mac (Intel)" })).toBeVisible();
    expect(app()).toHaveTextContent(/Apple menu, then About This Mac/);
    expect(app()).toHaveTextContent(/drag Reliant into Applications/);
  });

  it("offers the ARM build to Windows on ARM", async () => {
    setUserAgentData({ getHighEntropyValues: () => Promise.resolve({ architecture: "arm" }) });
    render(<PairMachinePanel />);
    expect(await screen.findByRole("link", { name: "Download for Windows ARM64" })).toBeVisible();
  });

  it("offers every build on a platform it does not know", () => {
    setPlatform("PlayStation");
    render(<PairMachinePanel />);
    expect(app()!.querySelectorAll("a[href*='Reliant-latest-']")).toHaveLength(8);
  });

  it("warns that the app joins the default organization when this tab is in another", () => {
    orgs.list = [{ id: "org-a", name: "Acme" }, { id: "org-b", name: "Beta" }];
    orgs.activeId = "org-b";
    render(<PairMachinePanel />);
    expect(app()).toHaveTextContent(
      "The app adds your computer to your default organization, Acme. To use it in Beta, make that your default organization before you sign in to the app.",
    );
  });

  it("says what to check after a few minutes", async () => {
    vi.useFakeTimers();
    render(<PairMachinePanel mode="bootstrap" />);
    expect(screen.queryByTestId("connect-wait-slow")).toBeNull();
    await tick(CONNECT_WAIT_PERSON_MS);
    const slow = screen.getByTestId("connect-wait-slow");
    expect(slow).toHaveTextContent(/app is still open/);
    expect(slow).toHaveTextContent(/signed in there as alice@example\.com/);
    expect(slow).toHaveTextContent(/sign out in the app and sign in again/);
    expect(slow).not.toHaveTextContent(/organization|keyring/);
  });
});

describe("the desktop wait's polling", () => {
  beforeEach(() => vi.useFakeTimers());

  it("reads the list every few seconds, for a bounded time", async () => {
    render(<PairMachinePanel mode="bootstrap" />);
    expect(registry.refresh).toHaveBeenCalledTimes(1);
    await tick(APPROVED_MACHINE_POLL_MS * 2);
    expect(registry.refresh).toHaveBeenCalledTimes(3);

    await tick(DESKTOP_WAIT_POLL_FOR_MS);
    registry.refresh.mockClear();
    await tick(APPROVED_MACHINE_POLL_MS * 3);
    expect(registry.refresh).not.toHaveBeenCalled();
  });

  it("pauses in a hidden tab and reads again on return", async () => {
    render(<PairMachinePanel mode="bootstrap" />);
    act(() => setVisibility("hidden"));
    registry.refresh.mockClear();
    await tick(APPROVED_MACHINE_POLL_MS * 4);
    expect(registry.refresh).not.toHaveBeenCalled();

    act(() => setVisibility("visible"));
    expect(registry.refresh).toHaveBeenCalledTimes(1);
    await tick(APPROVED_MACHINE_POLL_MS);
    expect(registry.refresh).toHaveBeenCalledTimes(2);
  });

  it("starts over when a download is started", async () => {
    render(<PairMachinePanel mode="bootstrap" />);
    await tick(DESKTOP_WAIT_POLL_FOR_MS + APPROVED_MACHINE_POLL_MS);
    registry.refresh.mockClear();

    fireEvent.click(screen.getByRole("link", { name: "Download for Windows x64" }));
    expect(registry.refresh).toHaveBeenCalledTimes(1);
    await tick(APPROVED_MACHINE_POLL_MS);
    expect(registry.refresh).toHaveBeenCalledTimes(2);
  });

  it("does not run for standing instructions", async () => {
    render(<PairMachinePanel mode="reference" />);
    await tick(APPROVED_MACHINE_POLL_MS * 3);
    expect(registry.refresh).not.toHaveBeenCalled();
    expect(screen.queryByTestId("connect-wait")).toBeNull();
  });

  it("turns into success by itself and stops", async () => {
    const onConnected = vi.fn();
    const { rerender } = render(<PairMachinePanel mode="bootstrap" onConnected={onConnected} />);
    registry.daemons = [laptop];
    rerender(<PairMachinePanel mode="bootstrap" onConnected={onConnected} />);
    expect(screen.getByText("laptop is connected")).toBeInTheDocument();
    expect(onConnected).toHaveBeenCalledWith("d-1");
    registry.refresh.mockClear();
    await tick(APPROVED_MACHINE_POLL_MS * 3);
    expect(registry.refresh).not.toHaveBeenCalled();
  });
});

describe("add mode on the desktop path", () => {
  it("keeps waiting for a new machine while one is already connected", () => {
    registry.daemons = [laptop];
    const onConnected = vi.fn();
    const { rerender } = render(<PairMachinePanel mode="add" onConnected={onConnected} />);
    expect(onConnected).not.toHaveBeenCalled();
    expect(app()).toHaveTextContent(/Waiting for your computer/);

    registry.daemons = [laptop, buildBox];
    rerender(<PairMachinePanel mode="add" onConnected={onConnected} />);
    expect(onConnected).toHaveBeenCalledWith("d-2");
    expect(screen.getByText("build-box is connected")).toBeInTheDocument();
  });

  it("does not take a failed first read as an empty list", () => {
    registry.answered = false;
    const onConnected = vi.fn();
    const { rerender } = render(<PairMachinePanel mode="add" onConnected={onConnected} />);
    registry.answered = true;
    registry.daemons = [laptop];
    rerender(<PairMachinePanel mode="add" onConnected={onConnected} />);
    expect(onConnected).not.toHaveBeenCalled();
  });
});
