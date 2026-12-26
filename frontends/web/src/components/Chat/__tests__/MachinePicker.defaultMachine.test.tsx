// Copyright (c) 2025 Reliant Labs
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { DEFAULT_MACHINE, LEAST_BUSY_MACHINE } from "@/lib/chatMachine";
import { MachinePicker } from "../MachinePicker";

const daemons = [
  { daemonId: "d-cicd", hostname: "cicd", status: DaemonStatus.ACTIVE },
  { daemonId: "d-default", hostname: "default", status: DaemonStatus.SUSPENDED, isDefault: true },
];

describe("MachinePicker: the default machine", () => {
  it("marks the default and offers Make default on every other machine", () => {
    const onMakeDefault = vi.fn();
    const onChange = vi.fn();
    render(
      <MachinePicker
        value={DEFAULT_MACHINE}
        onChange={onChange}
        daemons={daemons}
        defaultDaemon={daemons[1]}
        onMakeDefault={onMakeDefault}
      />,
    );
    expect(screen.getByTestId("machine-picker")).toHaveAccessibleName("Runs on: default");
    fireEvent.click(screen.getByTestId("machine-picker"));

    expect(screen.getByRole("option", { name: /default.*Default/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("button", { name: "Make default your default sandbox" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Make cicd your default sandbox" }));
    expect(onMakeDefault).toHaveBeenCalledWith("d-cicd");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("offers Automatic, names the machine it would pick, and makes it the default by clearing the other", () => {
    const onMakeDefault = vi.fn();
    const onChange = vi.fn();
    render(
      <MachinePicker
        value={DEFAULT_MACHINE}
        onChange={onChange}
        daemons={daemons}
        defaultDaemon={daemons[1]}
        automatic={{ daemonId: "d-cicd", isDefault: false }}
        onMakeDefault={onMakeDefault}
      />,
    );
    expect(screen.getByTestId("machine-picker")).toHaveAccessibleName("Runs on: default");
    fireEvent.click(screen.getByTestId("machine-picker"));
    const automatic = screen.getByTestId("machine-option-automatic");
    expect(automatic).toHaveTextContent("Automatic (least busy)Now: cicd");
    expect(automatic).toHaveAttribute("aria-selected", "false");
    fireEvent.click(screen.getByRole("button", { name: "Make Automatic your default" }));
    expect(onMakeDefault).toHaveBeenCalledWith("");
    fireEvent.click(automatic);
    expect(onChange).toHaveBeenCalledWith(LEAST_BUSY_MACHINE);
  });

  it("shows Automatic as the default of a user with no default machine", () => {
    const noDefault = daemons.map((d) => ({ ...d, isDefault: false }));
    render(
      <MachinePicker
        value={DEFAULT_MACHINE}
        onChange={vi.fn()}
        daemons={noDefault}
        defaultDaemon={noDefault[0]}
        automatic={{ daemonId: "d-cicd", isDefault: true }}
        onMakeDefault={vi.fn()}
      />,
    );
    expect(screen.getByTestId("machine-picker")).toHaveAccessibleName("Runs on: Automatic · cicd");
    fireEvent.click(screen.getByTestId("machine-picker"));
    expect(screen.getByTestId("machine-option-automatic")).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("machine-option-automatic")).toHaveTextContent("Default");
    expect(screen.getByTestId("machine-option-d-cicd")).toHaveAttribute("aria-selected", "false");
    expect(screen.queryByRole("button", { name: "Make Automatic your default" })).toBeNull();
  });

  it("offers nothing when the caller cannot set a default", () => {
    render(<MachinePicker value={DEFAULT_MACHINE} onChange={vi.fn()} daemons={daemons} />);
    fireEvent.click(screen.getByTestId("machine-picker"));
    expect(screen.queryByRole("button", { name: /your default sandbox/ })).toBeNull();
  });
});
