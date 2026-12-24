// Copyright (c) 2025 Reliant Labs

/** The top bar's environment scope: the console's one environment order, and no environment on a platform dashboard. */

import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { ConsoleNavExtrasProvider } from "../consoleNavExtras";
import { EnvScopeControl } from "../EnvScopeControl";
import { PLATFORM_SCOPE_LABEL } from "../envScope";

const LONG = [{ name: "prod", recorded: true }, { name: "dev", recorded: true }];

describe("EnvScopeControl", () => {
  it("offers the environments by default", async () => {
    const onChange = vi.fn();
    render(<EnvScopeControl value="prod" long={LONG} previews={[]} onChange={onChange} />);
    await userEvent.setup().click(screen.getByTestId("env-scope-dev"));
    expect(onChange).toHaveBeenCalledWith("dev");
    expect(screen.queryByTestId("env-scope-platform")).not.toBeInTheDocument();
  });

  it("shows the console's environment order whatever order it is given, and keeps the selection", () => {
    const given = [
      { name: "prod", recorded: true },
      { name: "e2e", recorded: true },
      { name: "dev", recorded: true },
      { name: "staging", recorded: true },
    ];
    render(<EnvScopeControl value="prod" long={given} previews={[]} onChange={vi.fn()} />);
    const segments = within(screen.getByTestId("env-scope"))
      .getAllByRole("button")
      .filter((button) => button.dataset.testid !== "env-scope-all");
    expect(segments.map((button) => button.textContent)).toEqual(["dev", "e2e", "prod", "staging"]);
    expect(screen.getByTestId("env-scope-prod")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("env-scope-dev")).toHaveAttribute("aria-pressed", "false");
    const select = screen.getByTestId<HTMLSelectElement>("env-scope-select");
    expect(select.value).toBe("prod");
    expect([...select.options].map((option) => option.value)).toEqual(["dev", "e2e", "prod", "staging", "all"]);
  });

  it("follows a release pipeline its options declare", () => {
    const given = [
      { name: "prod", recorded: true, after: ["staging"] },
      { name: "dev", recorded: true },
      { name: "staging", recorded: true, after: ["dev"] },
      { name: "demo", recorded: true },
    ];
    render(<EnvScopeControl value="staging" long={given} previews={[]} onChange={vi.fn()} />);
    const select = screen.getByTestId<HTMLSelectElement>("env-scope-select");
    expect([...select.options].map((option) => option.value)).toEqual(["dev", "staging", "prod", "demo", "all"]);
    expect(select.value).toBe("staging");
  });

  it("lets a host's explicit order lead", () => {
    render(
      <ConsoleNavExtrasProvider value={{ envOrder: ["prod"] }}>
        <EnvScopeControl value="dev" long={LONG} previews={[]} onChange={vi.fn()} />
      </ConsoleNavExtrasProvider>
    );
    expect(screen.getByTestId("env-scope-prod").compareDocumentPosition(screen.getByTestId("env-scope-dev"))).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING
    );
  });

  it("says platform-wide, and offers no environment, on a platform dashboard", () => {
    render(<EnvScopeControl value="prod" long={LONG} previews={[]} onChange={vi.fn()} platformWide />);
    expect(screen.getByTestId("env-scope-platform")).toHaveTextContent("platform-wide (not per environment)");
    expect(PLATFORM_SCOPE_LABEL).toBe("platform-wide (not per environment)");
    expect(screen.queryByTestId("env-scope")).not.toBeInTheDocument();
    expect(screen.queryByTestId("env-scope-select")).not.toBeInTheDocument();
    expect(screen.queryByTestId("env-scope-dev")).not.toBeInTheDocument();
  });
});
