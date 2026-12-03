// Copyright (c) 2026 Reliant Labs

/**
 * A machine that answered with a failure is shown as that answer: the reason
 * under Details, and, when its Reliant is too old for the project's forge pin,
 * what to run to update it.
 */

import { create } from "@bufbuild/protobuf";
import { render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { DaemonInfoSchema, DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";

const state = vi.hoisted(() => ({ daemons: [] as DaemonInfo[] }));
vi.mock("@/hooks/useDaemonStatus", () => ({ useDaemonStatus: () => state }));

import {
  DaemonCommandFailurePanel,
  FORGE_FAILED_TITLE,
  MACHINE_FORGE_TOO_OLD_TITLE,
} from "../DaemonCommandFailure";

const SKEW_TEXT =
  "forge command failed: exit 1: this forge is v1.0.17, but /Users/hannah/app/forge.yaml wants forge_version v1.29.1, and that forge could not be obtained";

describe("DaemonCommandFailurePanel", () => {
  it("tells an outdated Mac to update Reliant, with the machine's reason under Details", () => {
    state.daemons = [
      create(DaemonInfoSchema, {
        daemonId: "daemon-1",
        status: DaemonStatus.ACTIVE,
        platform: "darwin",
        daemonType: "self_hosted",
        version: "1.9.0",
        latestVersion: "1.52.2",
        updateAvailable: true,
      }),
    ];
    render(
      <DaemonCommandFailurePanel
        failure={{
          kind: "machine-forge-too-old",
          machineForge: "v1.0.17",
          projectForge: "v1.29.1",
          daemonId: "daemon-1",
          detail: SKEW_TEXT,
        }}
      />,
    );
    const panel = screen.getByTestId("machine-forge-too-old");
    expect(panel).toHaveTextContent(MACHINE_FORGE_TOO_OLD_TITLE);
    expect(MACHINE_FORGE_TOO_OLD_TITLE).toBe("Your Reliant CLI is too old for this project: update it");
    expect(panel).toHaveTextContent("The forge on your machine is v1.0.17");
    expect(panel).toHaveTextContent("wants v1.29.1");
    expect(panel).toHaveTextContent("Outdated: v1.9.0, latest v1.52.2");
    expect(within(panel).getByText("brew upgrade --cask reliant")).toBeInTheDocument();

    const details = screen.getByTestId("daemon-failure-details");
    expect(details.tagName).toBe("DETAILS");
    expect(details).not.toHaveAttribute("open");
    expect(details).toHaveTextContent(SKEW_TEXT);
  });

  it("offers every way to update when the machine is not in the list", () => {
    state.daemons = [];
    render(<DaemonCommandFailurePanel failure={{ kind: "machine-forge-too-old", detail: SKEW_TEXT }} />);
    const panel = screen.getByTestId("machine-forge-too-old");
    expect(within(panel).getByText("brew upgrade --cask reliant")).toBeInTheDocument();
    expect(within(panel).getByText("reliant update")).toBeInTheDocument();
  });

  it("shows any other failure as forge's own words, not as an unreachable machine", () => {
    render(
      <DaemonCommandFailurePanel
        failure={{ kind: "failed", detail: "forge command failed: exit 1: main.k:3: undefined name" }}
        what="this project's forge.yaml"
      />,
    );
    const panel = screen.getByTestId("daemon-command-failed");
    expect(panel).toHaveTextContent(FORGE_FAILED_TITLE);
    expect(panel).toHaveTextContent("Your machine answered");
    expect(panel).not.toHaveTextContent("isn't answering");
    expect(screen.getByTestId("daemon-failure-details")).toHaveTextContent("main.k:3: undefined name");
  });
});
