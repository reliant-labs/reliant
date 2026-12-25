import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import React from "react";
import { DaemonStatus } from "../../../gen/reliant/v1/daemon_registry_pb";

// ---------------------------------------------------------------------------
// A server that keeps a terminal across its machine's reconnects says so on
// "init" and then reports "paused" and "resumed". The terminal waits for its
// shell instead of replacing it after 6s. Without that field nothing changes:
// Terminal.daemonOffline.test.tsx, and the old-server case below.
// ---------------------------------------------------------------------------

/** Sockets opened during a test, so assertions can inspect them. */
const sockets: FakeWebSocket[] = [];

class FakeWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;

  readyState = FakeWebSocket.CONNECTING;
  onopen: (() => void) | null = null;
  onmessage: ((event: { data: string }) => void) | null = null;
  onerror: ((error: unknown) => void) | null = null;
  onclose: ((event: { code: number; reason: string }) => void) | null = null;
  closeCalls = 0;
  sent: string[] = [];

  url: string;

  constructor(url: string) {
    this.url = url;
    sockets.push(this);
  }

  send(data: string) {
    this.sent.push(data);
  }

  close(code = 1000, reason = "") {
    this.closeCalls += 1;
    if (this.readyState === FakeWebSocket.CLOSED) return;
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.({ code, reason });
  }

  /** The server created the session. An old server sends no `resumable`. */
  establish(resumable?: boolean) {
    this.readyState = FakeWebSocket.OPEN;
    this.onopen?.();
    this.receive({ type: "init", pid: 4242, session_id: "daemon-1", daemon_id: "machine-b", resumable });
  }

  receive(message: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify(message) });
  }
}

// --- Module mocks ----------------------------------------------------------
// Terminal.tsx pulls in xterm (canvas/WebGL), supabase, the gRPC client and two
// zustand stores. None of that is what these tests are about, so each is
// reduced to the smallest thing that lets the component mount in jsdom.

const daemonStatusMock = vi.hoisted(() => vi.fn());

vi.mock("../../../hooks/useDaemonStatus", () => ({
  useDaemonStatus: daemonStatusMock,
}));

const xtermWrites = vi.hoisted(() => [] as string[]);
const xtermInput = vi.hoisted(() => ({ type: (_data: string) => {} }));

vi.mock("@xterm/xterm", () => ({
  Terminal: class {
    cols = 80;
    rows = 24;
    options: Record<string, unknown> = {};
    open() {}
    loadAddon() {}
    write(data: string) {
      xtermWrites.push(data);
    }
    writeln(data: string) {
      xtermWrites.push(data);
    }
    clear() {}
    focus() {}
    dispose() {}
    onData(handler: (data: string) => void) {
      xtermInput.type = handler;
    }
    attachCustomKeyEventHandler() {}
  },
}));

vi.mock("@xterm/addon-fit", () => ({
  FitAddon: class {
    fit() {}
    dispose() {}
  },
}));

vi.mock("@xterm/addon-web-links", () => ({
  WebLinksAddon: class {
    dispose() {}
  },
}));

vi.mock("@xterm/addon-webgl", () => ({
  WebglAddon: class {
    onContextLoss() {}
    dispose() {}
  },
}));

vi.mock("@xterm/xterm/css/xterm.css", () => ({}));

vi.mock("../../../lib/supabase", () => ({
  supabase: { auth: { getSession: async () => ({ data: { session: { access_token: "t" } } }) } },
}));

vi.mock("@/lib/connect", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/connect")>()),
  reliantApiBaseUrl: () => "http://localhost:8080",
}));

// The store selections must return STABLE identities across renders. The main
// terminal effect lists updateSessionPID/setDaemonSessionId in its dependency
// array, so a mock that builds fresh closures per render tears the session down
// and reopens the socket on every re-render — which would mask exactly the
// behaviour under test.
const terminalStoreState = vi.hoisted(() => ({
  updateSessionPID: () => {},
  setDaemonSessionId: () => {},
  setSessionMachine: () => {},
  activeSessionId: "session-1",
}));

vi.mock("../../../store/terminalStore", () => ({
  useTerminalStore: (selector: (s: typeof terminalStoreState) => unknown) =>
    selector(terminalStoreState),
}));

const sidebarStoreState = vi.hoisted(() => ({ width: 300, diffHeightPercent: 50 }));

vi.mock("../../../store/sidebarStore", () => ({
  useSidebarStore: (selector: (s: typeof sidebarStoreState) => unknown) =>
    selector(sidebarStoreState),
}));

// The overlay's copy comes from the shared daemon-wait policy, which polls the
// control plane. Stub the hook to a fixed state so the assertions are about
// WHETHER the overlay renders, not about which escalation tier it picked.
vi.mock("../../../hooks/useDaemonWait", () => ({
  useDaemonWait: ({ waiting }: { waiting: boolean }) => ({
    state: waiting
      ? {
          tone: "waiting",
          title: "Waiting for your machine",
          detail: null,
          reason: null,
          shouldRetry: true,
          showRetry: false,
          showManage: false,
        }
      : null,
    elapsedMs: 0,
    daemon: null,
    retryNow: () => {},
  }),
}));

import { Terminal, TERMINAL_RESUME_TIMEOUT_MS } from "../Terminal";

const GRACE_MS = 6000;

function setMachine(status: DaemonStatus | undefined) {
  daemonStatusMock.mockReturnValue({
    daemons: status === undefined ? [] : [{ daemonId: "machine-b", status }],
    activeDaemon: undefined,
    loading: false,
    refresh: () => {},
  });
}

const terminal = () => React.createElement(Terminal, { sessionId: "session-1" });

async function settle(ms = 0) {
  await act(async () => {
    vi.advanceTimersByTime(ms);
    await Promise.resolve();
    await Promise.resolve();
  });
}

async function mountConnected(resumable?: boolean) {
  const view = render(terminal());
  await settle();
  const ws = sockets[0];
  await act(async () => ws.establish(resumable));
  const machineIs = async (status: DaemonStatus | undefined) => {
    setMachine(status);
    await act(async () => view.rerender(terminal()));
  };
  const receive = (message: Record<string, unknown>) => act(async () => ws.receive(message));
  return { ws, machineIs, receive };
}

const paused = () => screen.queryByText("Terminal paused");
const waiting = () => screen.queryByText("Waiting for your machine");

beforeEach(() => {
  sockets.length = 0;
  xtermWrites.length = 0;
  vi.stubGlobal("WebSocket", FakeWebSocket);
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  vi.useFakeTimers({ shouldAdvanceTime: true });
  setMachine(DaemonStatus.ACTIVE);
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  daemonStatusMock.mockReset();
});

describe("Terminal on a server that resumes it", () => {
  it("waits past 6s, sends nothing meanwhile, and continues on the same socket", async () => {
    const { ws, machineIs, receive } = await mountConnected(true);
    xtermInput.type("a");

    await receive({ type: "paused" });
    expect(paused()).toBeTruthy();
    await machineIs(DaemonStatus.DISCONNECTED);
    await settle(GRACE_MS * 3);
    xtermInput.type("lost");
    expect(ws.closeCalls).toBe(0);
    expect(paused()).toBeTruthy();

    // The list noticing first does not end a pause the server announced.
    await machineIs(DaemonStatus.ACTIVE);
    expect(paused()).toBeTruthy();
    await receive({ type: "resumed" });
    expect(paused()).toBeNull();
    xtermInput.type("b");
    await receive({ type: "output", data: "same shell" });

    expect(ws.sent.filter((m) => !m.startsWith("{"))).toEqual(["a", "b"]);
    expect(xtermWrites.join("")).toBe("same shell");
    await settle(TERMINAL_RESUME_TIMEOUT_MS * 2);
    expect(sockets).toHaveLength(1);
    expect(ws.closeCalls).toBe(0);
  });

  it("pauses at 6s when only the machine list noticed, and resumes with it", async () => {
    const { ws, machineIs } = await mountConnected(true);
    await machineIs(DaemonStatus.DISCONNECTED);
    await settle(GRACE_MS + 100);
    expect(paused()).toBeTruthy();
    await machineIs(DaemonStatus.ACTIVE);
    expect(paused()).toBeNull();
    expect(ws.closeCalls).toBe(0);
    expect(sockets).toHaveLength(1);
  });

  it("gives up after the bounded wait and waits for the machine as before", async () => {
    const { ws, machineIs, receive } = await mountConnected(true);
    await receive({ type: "paused" });
    await machineIs(DaemonStatus.DISCONNECTED);
    await settle(TERMINAL_RESUME_TIMEOUT_MS - 1000);
    expect(ws.closeCalls).toBe(0);
    await settle(1100);
    expect(ws.closeCalls).toBe(1);
    expect(waiting()).toBeTruthy();
    expect(xtermWrites.join("")).not.toContain("Session ended");

    await machineIs(DaemonStatus.ACTIVE);
    await settle();
    expect(sockets).toHaveLength(2);
  });

  it("opens a new shell when the machine is back but the session never resumes", async () => {
    const { receive } = await mountConnected(true);
    await receive({ type: "paused" });
    await settle(TERMINAL_RESUME_TIMEOUT_MS + 100);
    expect(sockets).toHaveLength(2);
    expect(paused()).toBeNull();
  });

  it("opens a new shell when the machine came back without this one", async () => {
    const { ws, receive } = await mountConnected(true);
    await receive({ type: "paused" });
    await receive({ type: "resumed" });
    await receive({ type: "error", code: "session_gone", data: "session not found: daemon-1" });
    await act(async () => ws.close(1011, "terminal session error"));
    await settle(2000);
    expect(sockets).toHaveLength(2);
    expect(xtermWrites.join("")).not.toContain("session not found");
  });

  it.each([
    ["suspended", DaemonStatus.SUSPENDED],
    ["failed", DaemonStatus.FAILED],
    ["removed", undefined],
  ])("closes at 6s for a machine that is %s", async (_name, status) => {
    const { ws, machineIs } = await mountConnected(true);
    await machineIs(status);
    await settle(GRACE_MS + 100);
    expect(paused()).toBeNull();
    expect(ws.closeCalls).toBe(1);
    expect(waiting()).toBeTruthy();
  });

  it("stops waiting when the machine turns out to be suspended", async () => {
    const { ws, machineIs, receive } = await mountConnected(true);
    await receive({ type: "paused" });
    await machineIs(DaemonStatus.DISCONNECTED);
    await settle(GRACE_MS + 100);
    expect(paused()).toBeTruthy();
    await machineIs(DaemonStatus.SUSPENDED);
    await settle();
    expect(ws.closeCalls).toBe(1);
    expect(waiting()).toBeTruthy();
  });
});

describe("Terminal on a server that does not resume it", () => {
  it("closes the socket at 6s and never pauses", async () => {
    const { ws, machineIs } = await mountConnected();
    await machineIs(DaemonStatus.DISCONNECTED);
    await settle(GRACE_MS - 500);
    expect(ws.closeCalls).toBe(0);
    await settle(600);
    expect(ws.closeCalls).toBe(1);
    expect(paused()).toBeNull();
    expect(waiting()).toBeTruthy();
  });
});
