/**
 * Connecting your own computer is PAIRING: `reliant daemon start` prints a
 * code, the person types it here, and this panel asks "Approve machine
 * <hostname>?". These pin that flow (no token is ever minted or shown), the
 * layout the earlier panel's defects shaped (install is a numbered step, it
 * folds once Reliant is demonstrably installed, the terminal step says how to
 * open a terminal), and what counts as "connected" in each mode.
 *
 * Once Reliant is demonstrably installed, install stops being a step: the
 * panel leads with the command and the downloads fold under the steps.
 */
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { renderWithQuery as render } from "@/test/renderWithQuery";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";

const mockUseDaemonStatus = vi.fn();
vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => mockUseDaemonStatus(),
}));
vi.mock("@/lib/event-context", () => ({
  useEventBus: () => ({ emit: vi.fn() }),
}));

// Pairing goes through the control plane; a build without one gets the
// token fallback instead (pinned at the bottom).
const cp = vi.hoisted(() => ({ url: "https://cp.example.test" as string | undefined }));
vi.mock("@/lib/constants", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/constants")>()),
  getControlPlaneURL: () => cp.url,
}));

const mockLookup = vi.fn();
const mockDecide = vi.fn();
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.example.test", hasControlPlane: true }));
vi.mock("@/services/controlPlane/pairing", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/services/controlPlane/pairing")>();
  return {
    ...actual,
    lookupPendingMachine: (code: string) => mockLookup(code),
    decidePendingMachine: (code: string, approved: boolean, orgId?: string | null) => mockDecide(code, approved, orgId),
  };
});

import { describeTerminal } from "@/components/ReliantDownloadOptions";
import { expectEveryCommandCopyable } from "@/test/commandBlocks";
import { useAuthStore } from "@/store/authStore";
import { APPROVED_MACHINE_POLL_MS, PairMachinePanel } from "../PairMachinePanel";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { myOrgsHandlers } from "@/test/orgsTransport";

beforeEach(() => setTransport(mockTransport(myOrgsHandlers({ listMyOrganizations: async () => ({ orgs: [{ id: "org-a", name: "Acme", slug: "acme", role: "owner", isOwner: true, isDefault: true }], defaultOrgId: "org-a" }) }))));
afterEach(() => setTransport(null));

function setPlatform(platform: string) {
  Object.defineProperty(navigator, "platform", { value: platform, configurable: true });
}

function daemonsState(daemons: Partial<DaemonInfo>[]) {
  const list = daemons as DaemonInfo[];
  return {
    daemons: list,
    activeDaemon: list.find((d) => d.status === DaemonStatus.ACTIVE),
    loading: false,
  };
}

beforeEach(() => {
  // The panel lives in the signed-in app; useMyOrgs fetches only for a signed-in user (#2669).
  useAuthStore.setState({ user: { id: "alice" } as never });
  cp.url = "https://cp.example.test";
  mockUseDaemonStatus.mockReturnValue(daemonsState([]));
  setPlatform("Win32");
  (window as { electronAPI?: unknown }).electronAPI = undefined;
  mockLookup.mockResolvedValue({
    userCode: "BDFG-HJKL",
    kind: "machine",
    hostname: "build-box.local",
    platform: "linux/amd64",
    clientId: "reliant-cli",
    scopes: ["daemon:connect"],
    expiresAt: "",
  });
  mockDecide.mockResolvedValue(undefined);
});

afterEach(() => vi.clearAllMocks());

describe("pairing by code", () => {
  it("shows the start command with nothing to paste into it", () => {
    render(<PairMachinePanel />);
    // More than one: the folded no-code hint repeats the command.
    expect(screen.getAllByText(/reliant daemon start/).length).toBeGreaterThan(0);
    expect(screen.queryByText(/--token/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Generate token/i })).not.toBeInTheDocument();
  });

  it("looks the typed code up and asks to approve that machine by name", async () => {
    const user = userEvent.setup();
    render(<PairMachinePanel />);

    await user.type(screen.getByLabelText("Pairing code"), "bdfghjkl");
    expect(screen.getByLabelText("Pairing code")).toHaveValue("BDFG-HJKL");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByText("Approve machine build-box.local?")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Approve" }));

    // The machine is approved into the org the picker shows (one org: the default).
    await waitFor(() => expect(mockDecide).toHaveBeenCalledWith("BDFG-HJKL", true, "org-a"));
    expect(await screen.findByText(/Waiting for build-box.local to connect/)).toBeInTheDocument();
  });

  it("declines a machine the person does not recognise", async () => {
    const user = userEvent.setup();
    render(<PairMachinePanel />);
    await user.type(screen.getByLabelText("Pairing code"), "BDFG-HJKL");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await user.click(await screen.findByRole("button", { name: "Not my computer" }));
    expect(mockDecide).toHaveBeenCalledWith("BDFG-HJKL", false, null);
    expect(await screen.findByText(/Declined/)).toBeInTheDocument();
  });

  it("says so when no machine is waiting with the code", async () => {
    const { PairingError } = await import("@/services/controlPlane/pairing");
    mockLookup.mockRejectedValue(new PairingError("nope", true));
    const user = userEvent.setup();
    render(<PairMachinePanel />);
    await user.type(screen.getByLabelText("Pairing code"), "BDFG-HJKL");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByText(/No computer is waiting with that code/)).toBeInTheDocument();
  });

  it("does not approve a CLI sign-in's code as a machine", async () => {
    mockLookup.mockResolvedValue({
      userCode: "BDFG-HJKL",
      kind: "cli_login",
      hostname: "build-box.local",
      platform: "linux/amd64",
      clientId: "reliant-cli",
      scopes: ["reliant:api"],
      expiresAt: "",
    });
    const user = userEvent.setup();
    render(<PairMachinePanel />);
    await user.type(screen.getByLabelText("Pairing code"), "BDFG-HJKL");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByText(/That code signs in the Reliant CLI, not a sandbox/)).toBeInTheDocument();
    expect(screen.queryByText(/Approve machine/)).not.toBeInTheDocument();
    expect(mockDecide).not.toHaveBeenCalled();
  });

  // The silent case: a machine whose CLI is signed in to ANOTHER account
  // connects there on `daemon start` and prints no code, so this panel would
  // wait forever. The hint names the way out — sign out, start again.
  it("tells a person with no code how to sign the machine out and retry", () => {
    render(<PairMachinePanel mode="bootstrap" />);
    const hint = screen.getByTestId("pair-no-code-hint");
    expect(hint).toHaveTextContent(/Not seeing a code\?/);
    expect(hint).toHaveTextContent(/another account/);
    expect(hint).toHaveTextContent(/reliant auth logout/);
    expect(hint).toHaveTextContent(/reliant daemon start/);
  });

  it("drops the no-code hint once a code has been found", async () => {
    const user = userEvent.setup();
    render(<PairMachinePanel />);
    await user.type(screen.getByLabelText("Pairing code"), "BDFG-HJKL");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(await screen.findByText("Approve machine build-box.local?")).toBeInTheDocument();
    expect(screen.queryByTestId("pair-no-code-hint")).not.toBeInTheDocument();
  });

  it("starts from a code the CLI's link carried", () => {
    render(<PairMachinePanel initialCode="bdfg-hjkl" />);
    expect(screen.getByLabelText("Pairing code")).toHaveValue("BDFG-HJKL");
  });
});

describe("after approval", () => {
  // Onboarding has no update stream, so nothing pushes the new machine in:
  // without its own look, an approved machine sat unseen until the 60s poll.
  it("re-reads the machine list every few seconds until the approved machine connects", async () => {
    const refresh = vi.fn();
    mockUseDaemonStatus.mockReturnValue({ ...daemonsState([]), refresh });
    const user = userEvent.setup();
    const onApproved = vi.fn();
    const { rerender } = render(<PairMachinePanel mode="bootstrap" onApproved={onApproved} />);
    await user.type(screen.getByLabelText("Pairing code"), "BDFG-HJKL");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    const approve = await screen.findByRole("button", { name: "Approve" });
    await waitFor(() => expect(approve).toBeEnabled());

    // Fake timers from the approval on, so the look's interval is theirs.
    vi.useFakeTimers();
    try {
      fireEvent.click(approve);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(0);
      });
      expect(screen.getByText(/Waiting for build-box.local to connect/)).toBeInTheDocument();
      expect(onApproved).toHaveBeenCalledWith(expect.objectContaining({ hostname: "build-box.local" }));
      expect(refresh).toHaveBeenCalledTimes(1);

      await act(async () => {
        await vi.advanceTimersByTimeAsync(APPROVED_MACHINE_POLL_MS * 2);
      });
      expect(refresh).toHaveBeenCalledTimes(3);

      // Connected: the look stops.
      mockUseDaemonStatus.mockReturnValue({
        ...daemonsState([{ daemonId: "d-1", name: "build-box", status: DaemonStatus.ACTIVE }]),
        refresh,
      });
      rerender(<PairMachinePanel mode="bootstrap" onApproved={onApproved} />);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(APPROVED_MACHINE_POLL_MS * 3);
      });
      expect(refresh).toHaveBeenCalledTimes(3);
    } finally {
      vi.useRealTimers();
    }
  });

  it("never shows a raw transport error when recording the answer fails", async () => {
    mockDecide.mockRejectedValue(new Error("[unimplemented] HTTP 404"));
    const user = userEvent.setup();
    render(<PairMachinePanel />);
    await user.type(screen.getByLabelText("Pairing code"), "BDFG-HJKL");
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await user.click(await screen.findByRole("button", { name: "Approve" }));
    expect(await screen.findByText(/Could not record your answer/)).toBeInTheDocument();
    expect(screen.queryByText(/unimplemented|HTTP 404/)).not.toBeInTheDocument();
  });
});

describe("what counts as connected", () => {
  it("in add mode, only a machine that was not there when the panel opened", async () => {
    const onConnected = vi.fn();
    const existing = { daemonId: "d-1", name: "laptop", status: DaemonStatus.ACTIVE };
    mockUseDaemonStatus.mockReturnValue(daemonsState([existing]));
    const { rerender } = render(<PairMachinePanel mode="add" onConnected={onConnected} />);
    expect(onConnected).not.toHaveBeenCalled();

    mockUseDaemonStatus.mockReturnValue(
      daemonsState([existing, { daemonId: "d-2", name: "build-box", status: DaemonStatus.ACTIVE }]),
    );
    rerender(<PairMachinePanel mode="add" onConnected={onConnected} />);
    await waitFor(() => expect(onConnected).toHaveBeenCalledWith("d-2"));
    expect(screen.getByText("build-box is connected")).toBeInTheDocument();
  });

  it("in bootstrap mode, any connected machine", async () => {
    const onConnected = vi.fn();
    mockUseDaemonStatus.mockReturnValue(
      daemonsState([{ daemonId: "d-1", name: "laptop", status: DaemonStatus.ACTIVE }]),
    );
    render(<PairMachinePanel mode="bootstrap" onConnected={onConnected} />);
    await waitFor(() => expect(onConnected).toHaveBeenCalledWith("d-1"));
  });

  it("in reference mode, never reports up", () => {
    const onConnected = vi.fn();
    mockUseDaemonStatus.mockReturnValue(
      daemonsState([{ daemonId: "d-1", name: "laptop", status: DaemonStatus.ACTIVE }]),
    );
    render(<PairMachinePanel mode="reference" onConnected={onConnected} />);
    expect(onConnected).not.toHaveBeenCalled();
    expect(screen.getByLabelText("Pairing code")).toBeInTheDocument();
  });
});

describe("layout", () => {
  it("numbers install, run, approve — nothing the user must do is unnumbered", () => {
    const { container } = render(<PairMachinePanel />);
    const sections = container.querySelectorAll("section");
    expect(sections).toHaveLength(2);
    expect(sections[0]).toHaveTextContent(/Download \/ install/i);
    expect(sections[1]).toHaveTextContent(/Run the command/i);
    expect(sections[1]).toHaveTextContent(/Enter pairing code/i);
    for (const n of ["1", "2", "3"]) expect(screen.getByText(n)).toBeInTheDocument();
  });

  // One primary path: once Reliant is demonstrably installed, installing is
  // not a step. The panel leads with the command, and the downloads fold under
  // the steps rather than disappearing.
  it("leads with the command once the account has a machine, keeping downloads one click away", async () => {
    mockUseDaemonStatus.mockReturnValue(daemonsState([{ daemonId: "d1" }]));
    const user = userEvent.setup();
    const { container } = render(<PairMachinePanel />);
    const sections = container.querySelectorAll("section");
    expect(sections).toHaveLength(1);
    expect(sections[0]).toHaveTextContent(/1Run the command/);
    expect(sections[0]).toHaveTextContent(/2Enter pairing code/);
    expect(screen.queryByText(/Download \/ install/i)).not.toBeInTheDocument();

    const install = screen.getByText("Install Reliant on another computer").closest("details")!;
    expect(install).not.toHaveAttribute("open");
    await user.click(screen.getByText("Install Reliant on another computer"));
    expect(install).toHaveAttribute("open");
    expect(install).toHaveTextContent(/Download for/i);
  });

  it("leads with the command in the desktop app too", () => {
    (window as { electronAPI?: unknown }).electronAPI = {};
    const { container } = render(<PairMachinePanel mode="bootstrap" />);
    expect(container.querySelectorAll("section")).toHaveLength(1);
    expect(screen.getByText("Install Reliant on another computer")).toBeInTheDocument();
  });

  it("names PowerShell on Windows and gives no keystroke on an unknown platform", () => {
    render(<PairMachinePanel />);
    const help = screen.getByText("More help").closest("details")!;
    expect(help).not.toHaveAttribute("open");
    expect(help.textContent).toMatch(/PowerShell/);
    expect(screen.getByLabelText("Pairing code")).toBeVisible();
    const generic = describeTerminal("unknown");
    expect(generic.name).toBe("a terminal");
    expect(generic.howToOpen).not.toMatch(/⌘|Win|Ctrl/);
  });
});

describe("a deployment with no control plane", () => {
  it("points to an access token instead of a pairing code", () => {
    cp.url = undefined;
    render(<PairMachinePanel />);
    expect(screen.getByTestId("pair-token-fallback")).toHaveTextContent(/reliant daemon start --token/);
    expect(screen.queryByLabelText("Pairing code")).not.toBeInTheDocument();
    expect(screen.queryByTestId("pair-no-code-hint")).not.toBeInTheDocument();
    expectEveryCommandCopyable(document.body);
  });
});

describe("every command has a copy button", () => {
  it.each([
    ["add", "MacIntel"],
    ["bootstrap", "Win32"],
    ["reference", "Linux x86_64"],
  ] as const)("in %s mode on %s", (mode, platform) => {
    setPlatform(platform);
    const { container } = render(<PairMachinePanel mode={mode} />);
    expectEveryCommandCopyable(container);
  });
});
