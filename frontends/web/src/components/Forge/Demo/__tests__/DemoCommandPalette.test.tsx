// Copyright (c) 2026 Reliant Labs

/**
 * The demo's palette (DemoCommandPalette): the app's commands, every one
 * listed; the account's (Usage & billing, Settings and its sections) are
 * disabled — grayed with "Not available in the demo", skipped by the
 * highlight and Enter, and a click runs nothing. The app's palette, with no
 * `disabledCommands`, disables nothing.
 */

import { act, fireEvent, render, screen } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider, type AnyRouter } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { CommandPalette } from "@/components/Layout/CommandPalette";

import { DEMO_PALETTE_DISABLED, DemoCommandPalette } from "../DemoCommandPalette";

const REASON = "Not available in the demo";

// jsdom has no layout: the palette scrolls its highlighted row into view.
beforeAll(() => {
  Element.prototype.scrollIntoView ??= vi.fn();
});

async function renderInRouter(element: (onClose: () => void) => ReactNode) {
  const onClose = vi.fn();
  const rootRoute = createRootRoute({ component: () => element(onClose) });
  const router: AnyRouter = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/inbox"] }) });
  await act(async () => {
    render(<RouterProvider router={router} />);
  });
  await screen.findByPlaceholderText("Type a command...");
  return { onClose, router };
}

/** The command row with this title (its button, or the disabled row). */
const rowOf = (title: string) => screen.getByText(title, { selector: "div.text-sm" }).closest("[data-index]") as HTMLElement;
const highlighted = () => document.querySelector("[data-index].border-primary");

describe("the demo's command palette", () => {
  it("lists the account's commands disabled, with the reason, and every other command working", async () => {
    await renderInRouter((onClose) => <DemoCommandPalette isOpen onClose={onClose} inWorkspace={false} />);
    for (const title of ["Usage & billing", "Settings", "Keyboard Shortcuts"]) {
      const row = rowOf(title);
      expect(row, title).toHaveAttribute("aria-disabled", "true");
      expect(row, title).toHaveAttribute("title", REASON);
      expect(row, title).toHaveAttribute("data-disabled");
      expect(row.tagName, title).not.toBe("BUTTON");
      expect(row.className, title).toContain("text-muted-foreground");
      expect(row.className, title).toContain("cursor-not-allowed");
      expect(row, title).toHaveTextContent(REASON);
    }
    expect(document.querySelectorAll("[data-disabled]").length).toBeGreaterThanOrEqual(3);
    expect(DEMO_PALETTE_DISABLED).toEqual(expect.arrayContaining(["usage-billing", "settings", "shortcuts"]));
    // The rest are the app's buttons.
    expect(rowOf("Switch project…").tagName).toBe("BUTTON");
    expect(rowOf("Switch project…")).not.toHaveAttribute("aria-disabled");
  });

  it("runs nothing on a click of a disabled command", async () => {
    const { onClose, router } = await renderInRouter((close) => <DemoCommandPalette isOpen onClose={close} inWorkspace={false} />);
    fireEvent.click(rowOf("Settings"));
    fireEvent.mouseEnter(rowOf("Settings"));
    expect(onClose).not.toHaveBeenCalled();
    expect(router.state.location.pathname).toBe("/inbox");
    expect(rowOf("Settings").className).not.toContain("border-primary");
  });

  it("never highlights a disabled command, and Enter on a list of only disabled ones runs nothing", async () => {
    const { onClose, router } = await renderInRouter((close) => <DemoCommandPalette isOpen onClose={close} inWorkspace={false} />);
    const input = screen.getByPlaceholderText("Type a command...");
    const total = document.querySelectorAll("[data-index]").length;
    for (let i = 0; i < total + 2; i++) {
      expect(highlighted(), `step ${i}`).not.toBeNull();
      expect(highlighted()).not.toHaveAttribute("data-disabled");
      fireEvent.keyDown(input, { key: "ArrowDown" });
    }
    for (let i = 0; i < total + 2; i++) {
      fireEvent.keyDown(input, { key: "ArrowUp" });
      expect(highlighted()).not.toHaveAttribute("data-disabled");
    }
    fireEvent.change(input, { target: { value: "invoice" } });
    expect(rowOf("Usage & billing")).toHaveAttribute("aria-disabled", "true");
    expect(highlighted()).toBeNull();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onClose).not.toHaveBeenCalled();
    expect(router.state.location.pathname).toBe("/inbox");
  });
});

describe("the app's command palette", () => {
  it("disables nothing without disabledCommands", async () => {
    await renderInRouter((onClose) => <CommandPalette isOpen onClose={onClose} inWorkspace={false} />);
    expect(document.querySelector("[aria-disabled], [data-disabled]")).toBeNull();
    expect(rowOf("Settings").tagName).toBe("BUTTON");
    expect(rowOf("Usage & billing").tagName).toBe("BUTTON");
    // The first command is highlighted, as before.
    expect(highlighted()).toHaveAttribute("data-index", "0");
  });
});
