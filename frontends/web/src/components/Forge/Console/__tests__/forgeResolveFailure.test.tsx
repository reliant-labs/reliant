// Copyright (c) 2026 Reliant Labs

/**
 * The console's way in, for a project whose machine answered with a failure:
 * it says what the machine said (an old forge, with the update command)
 * instead of "its daemon could not be asked".
 */

import { BinaryWriter } from "@bufbuild/protobuf/wire";
import { Code, ConnectError } from "@connectrpc/connect";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

const state = vi.hoisted(() => ({ topologyError: null as unknown }));

vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("@/lib/shell", () => ({ isForgeShell: () => false }));
vi.mock("@/hooks/forge-queries", () => ({
  useForgeTopology: () => ({ isLoading: false, error: state.topologyError, data: undefined }),
}));
vi.mock("@/hooks/useDaemonStatus", () => ({ useDaemonStatus: () => ({ daemons: [] }) }));
vi.mock("@/hooks/project-queries", () => ({
  fetchProjects: async () => [{ id: "p1", name: "My App" }],
  useProject: () => ({ id: "p1", name: "My App" }),
}));
vi.mock("@/store/projectStore", () => {
  const store = { currentProject: null, restoreLastProject: async () => false };
  const useProjectStore = (selector: (s: typeof store) => unknown) => selector(store);
  useProjectStore.getState = () => store;
  return { useProjectStore };
});
vi.mock("../../ForgeProjectPicker", () => ({ ForgeProjectPicker: () => null }));

import { ForgeResolve } from "../ForgeResolve";

function errorInfo(reason: string, metadata: Record<string, string>): Uint8Array {
  const w = new BinaryWriter().uint32(10).string(reason).uint32(18).string("reliantlabs.io");
  for (const [k, v] of Object.entries(metadata)) {
    w.uint32(26).bytes(new BinaryWriter().uint32(10).string(k).uint32(18).string(v).finish());
  }
  return w.finish();
}

describe("ForgeResolve, when the project's machine answered with a failure", () => {
  it("says the machine's Reliant is too old, not that its daemon could not be asked", async () => {
    const err = new ConnectError(
      "forge command failed: exit 1: this forge is v1.0.17, but /Users/hannah/app/forge.yaml wants forge_version v1.29.1, and that forge could not be obtained",
      Code.FailedPrecondition,
      new Headers({ "x-forge-error-reason": "machine_forge_too_old" }),
    );
    err.details.push({
      type: "google.rpc.ErrorInfo",
      value: errorInfo("MACHINE_FORGE_TOO_OLD", { machine_forge_version: "v1.0.17", project_forge_version: "v1.29.1" }),
    });
    state.topologyError = err;
    render(<ForgeResolve project="p1" target={(name) => `/apps/${name}`} />);

    const note = await screen.findByTestId("forge-resolve-note");
    expect(note).toHaveTextContent("forge failed on the machine that holds it");
    expect(note).not.toHaveTextContent("could not be asked");
    expect(screen.getByTestId("machine-forge-too-old")).toHaveTextContent(
      "Your Reliant CLI is too old for this project: update it",
    );
    expect(screen.getByTestId("daemon-failure-details")).toHaveTextContent("wants forge_version v1.29.1");
  });

  it("keeps saying the daemon could not be asked when it did not answer", async () => {
    state.topologyError = new ConnectError("no daemon connected", Code.Unavailable);
    render(<ForgeResolve project="p1" target={(name) => `/apps/${name}`} />);
    expect(await screen.findByTestId("forge-resolve-note")).toHaveTextContent("its daemon could not be asked");
    expect(screen.queryByTestId("machine-forge-too-old")).toBeNull();
  });
});
