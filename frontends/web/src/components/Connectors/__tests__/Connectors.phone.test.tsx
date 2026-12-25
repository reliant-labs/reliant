/**
 * Connectors on a phone: a connector opens as its own screen, kept in the URL
 * so Back returns to the list.
 */
import { connection, mocks, renderPage, resetMocks, row, serve } from "./harness";

import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ConnectionStatus } from "@/gen/reliant/v1/connection_pb";
import { NARROW_VIEWPORT_QUERY } from "@/hooks/useNarrowViewport";

const connections = [connection({ id: "c-gh", integrationId: "github", name: "Work", accountLabel: "alex-example", status: ConnectionStatus.ACTIVE })];

beforeEach(() => {
  resetMocks();
  // jsdom has no matchMedia; this one is a phone.
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: query === NARROW_VIEWPORT_QUERY,
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
  serve({ connections });
});

afterEach(() => vi.unstubAllGlobals());

describe("Connectors on a phone", () => {
  it("opens a row as its own screen, in the URL", async () => {
    renderPage();
    const item = await row("github");
    const button = within(item).getByRole("button", { name: /GitHub/ });
    expect(button).not.toHaveAttribute("aria-expanded");
    await userEvent.click(button);
    const [to] = mocks.navigate.mock.calls[0]! as [{ replace: boolean; search: (prev: object) => Record<string, unknown> }];
    expect(to.replace).toBe(false);
    expect(to.search({})).toEqual({ connector: "github" });
  });

  it("shows the connector alone, with a way back to the list", async () => {
    mocks.search = { connector: "github" };
    renderPage();
    expect(await screen.findByRole("heading", { level: 1, name: "GitHub" })).toBeInTheDocument();
    expect(screen.getByRole("list", { name: "GitHub accounts" })).toBeInTheDocument();
    expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Back to connectors" }));
    // Opened by link, not from the list: replace, so Back does not loop.
    const [to] = mocks.navigate.mock.calls[0]! as [{ replace: boolean; search: (prev: object) => Record<string, unknown> }];
    expect(to.replace).toBe(true);
    expect(to.search({ connector: "github" })).toEqual({ connector: undefined });
  });
});
