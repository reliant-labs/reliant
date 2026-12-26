import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";

import { createTestQueryClient } from "@/test/renderWithQuery";
import { DaemonInfoSchema, DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";

// ---------------------------------------------------------------------------
// Prod 2026-12-16: a chat was pinned to a laptop's old identity, offline since
// it registered again under a new one. The terminal's server named that old
// machine, but the wait card narrated the list's first machine — the laptop,
// connected — through the cloud cold-start copy: "This is longer than usual.
// It should still connect on its own". The machine was never coming, and the
// user, whose terminal said "connected", was told to wait.
// ---------------------------------------------------------------------------

vi.mock("@/services/controlPlane/capabilities", () => ({
  capabilities: { cloudDaemons: true },
}));

const listDaemons = vi.hoisted(() => vi.fn());
import { useDaemonWait } from "../useDaemonWait";
import { setTransport } from "@/lib/connect";
import { daemonRegistryTransport } from "@/test/daemonRegistry";

beforeEach(() => setTransport(daemonRegistryTransport({ listDaemons: () => listDaemons() })));
afterEach(() => setTransport(null));

function machine(daemonId: string, status: DaemonStatus, daemonType = "self_hosted"): DaemonInfo {
  return create(DaemonInfoSchema, { daemonId, status, daemonType });
}

const NEW = machine("22301fee", DaemonStatus.ACTIVE);
const OLD = machine("46e3682b", DaemonStatus.DISCONNECTED);

let client: QueryClient;
function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

beforeEach(() => {
  vi.useFakeTimers();
  client = createTestQueryClient();
  listDaemons.mockReset();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

async function settle(ms = 100) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

describe("useDaemonWait with the machine the surface is waiting on", () => {
  it("narrates that machine, not the list's first", async () => {
    listDaemons.mockResolvedValue({ daemons: [NEW, OLD] });
    const { result } = renderHook(() => useDaemonWait({ waiting: true, daemonId: OLD.daemonId }), { wrapper });
    await settle();

    expect(result.current.daemon?.daemonId).toBe(OLD.daemonId);
    expect(result.current.state?.title).toBe("Your machine disconnected");

    await settle(61_000);
    expect(result.current.state?.detail ?? "").not.toMatch(/connect on its own/);
    expect(result.current.state?.showManage).toBe(true);
  });

  it("still guesses when the surface does not know its machine", async () => {
    listDaemons.mockResolvedValue({ daemons: [NEW, OLD] });
    const { result } = renderHook(() => useDaemonWait({ waiting: true }), { wrapper });
    await settle();
    expect(result.current.daemon?.daemonId).toBe(NEW.daemonId);
  });

  it("says a self-hosted machine waits on its owner, not on provisioning", async () => {
    listDaemons.mockResolvedValue({ daemons: [machine("laptop", DaemonStatus.PENDING)] });
    const { result } = renderHook(() => useDaemonWait({ waiting: true, daemonId: "laptop" }), { wrapper });
    await settle();
    expect(result.current.state?.title).toBe("Waiting for your machine");

    await settle(61_000);
    expect(result.current.state?.detail).toMatch(/reliant daemon start/);
  });

  it("keeps the cold-start copy for a cloud machine", async () => {
    listDaemons.mockResolvedValue({ daemons: [machine("sandbox", DaemonStatus.PENDING, "managed")] });
    const { result } = renderHook(() => useDaemonWait({ waiting: true, daemonId: "sandbox" }), { wrapper });
    await settle();
    expect(result.current.state?.title).toBe("Starting your machine");
  });
});
