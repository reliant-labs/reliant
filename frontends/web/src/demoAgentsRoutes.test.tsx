import { createRootRoute } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import { ShellFrameContext, useNavDrawer } from "./components/Layout/shell/shellFrame";
import { createDemoAgentsRoutes } from "./demoAgentsRoutes";
import { SandboxesPage } from "./demoSandboxesPage";

vi.mock("./lib/lazyRoute", () => ({ lazyRoute: () => () => null }));
vi.mock("./components/Settings/cloud/machines", () => ({ MachinesSection: () => null }));

const realMatchMedia = window.matchMedia;

afterEach(() => {
  cleanup();
  useNavDrawer.getState().setOpen(false);
  Object.defineProperty(window, "matchMedia", { configurable: true, writable: true, value: realMatchMedia });
});

it.each(["/settings/machines", "/settings/machines/$machineId"])("mounts the sandboxes page at %s", (path) => {
  const root = createRootRoute();
  expect(createDemoAgentsRoutes(() => root).some((candidate) => candidate.options.path === path)).toBe(true);
});

it("can reopen the phone drawer from the sandboxes page", () => {
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (query: string) => ({
      matches: true,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(() => false),
    }),
  });
  render(
    <ShellFrameContext.Provider value={{ inShell: true, navDocked: false }}>
      <SandboxesPage />
    </ShellFrameContext.Provider>,
  );
  expect(useNavDrawer.getState().open).toBe(false);
  fireEvent.click(screen.getByRole("button", { name: "Show sidebar" }));
  expect(useNavDrawer.getState().open).toBe(true);
});
