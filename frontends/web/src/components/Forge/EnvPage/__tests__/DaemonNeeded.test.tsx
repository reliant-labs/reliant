// Copyright (c) 2025 Reliant Labs

/**
 * A daemon-backed tab on a server whose operator turned the forge API off says
 * so. It must not blame the user's daemon — no daemon was asked — nor offer a
 * retry, which cannot change the server's answer.
 */

import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";

import { FORGE_API_DISABLED_COPY } from "@/lib/forgeApiDisabled";

import { DAEMON_OFFLINE_COPY, DaemonNeeded } from "../DaemonNeeded";

describe("DaemonNeeded", () => {
  it("blames the daemon, and offers a retry, when it is offline", () => {
    render(<DaemonNeeded what="what forge env up is running for dev on your machine" onRetry={vi.fn()} />);
    expect(screen.getByTestId("daemon-needed")).toHaveTextContent(DAEMON_OFFLINE_COPY);
    expect(screen.getByTestId("daemon-retry")).toBeInTheDocument();
  });

  it("says the forge API is off, with no retry, when the server disabled it", () => {
    render(
      <DaemonNeeded
        what="what forge env up is running for dev on your machine"
        detail="the forge API is disabled in this deployment"
        onRetry={vi.fn()}
        forgeDisabled
      />
    );
    const panel = screen.getByTestId("forge-api-disabled");
    expect(panel).toHaveTextContent(FORGE_API_DISABLED_COPY);
    expect(panel).toHaveTextContent("this tab can't show what forge env up is running for dev on your machine.");
    expect(panel).not.toHaveTextContent(DAEMON_OFFLINE_COPY);
    expect(screen.queryByTestId("daemon-needed")).toBeNull();
    expect(screen.queryByTestId("daemon-retry")).toBeNull();
  });

  it("shows a machine's own failure as that, not as a daemon that isn't answering", () => {
    const error = new ConnectError(
      "forge command failed: exit 1: deploy/kcl/dev/main.k:3: undefined name",
      Code.FailedPrecondition,
      new Headers({ "x-forge-error-reason": "forge_command_failed" }),
    );
    render(<DaemonNeeded what="what forge env up is running for dev" onRetry={vi.fn()} error={error} />);
    expect(screen.getByTestId("daemon-command-failed")).toHaveTextContent("main.k:3: undefined name");
    expect(screen.queryByTestId("daemon-needed")).toBeNull();
    expect(screen.queryByText(DAEMON_OFFLINE_COPY)).toBeNull();
  });

  it("still blames the daemon for an error that is not the machine's answer", () => {
    render(<DaemonNeeded what="x" error={new ConnectError("no daemon connected", Code.Unavailable)} />);
    expect(screen.getByTestId("daemon-needed")).toHaveTextContent(DAEMON_OFFLINE_COPY);
  });
});
