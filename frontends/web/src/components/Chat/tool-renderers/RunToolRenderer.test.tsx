import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import type { ReactNode } from "react";

import { ToolContentArea } from "./index";
import { RunToolRenderer } from "./RunToolRenderer";
import type { ToolRenderContext } from "./types";

// start_run and get_run name a run the agent started or read. The run id they
// report is the chat id, which is what /runs/$runId takes — so the renderer's
// one job is to make that id a link a person can follow.

function renderWithRouter(ui: ReactNode) {
  const rootRoute = createRootRoute({ component: () => <Outlet /> });
  const routes = [
    createRoute({ getParentRoute: () => rootRoute, path: "/", component: () => <>{ui}</> }),
    createRoute({ getParentRoute: () => rootRoute, path: "/workflows/runs/$runId" }),
  ];
  const router = createRouter({
    routeTree: rootRoute.addChildren(routes),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  return render(<RouterProvider router={router} />);
}

function ctx(overrides: Partial<ToolRenderContext> = {}): ToolRenderContext {
  return {
    toolName: "start_run",
    toolCallId: "tool-1",
    input: { workflow: "builtin://agent", message: "Fix the flaky test", title: "Fix flake" },
    result: undefined,
    chatId: "parent-chat",
    isExpanded: true,
    isCompleted: false,
    isExecuting: true,
    isPreparing: false,
    hasFailed: false,
    ...overrides,
  };
}

describe("RunToolRenderer", () => {
  it("start_run links the started run from the result's text", async () => {
    renderWithRouter(
      <RunToolRenderer
        ctx={ctx({
          isCompleted: true,
          isExecuting: false,
          result: {
            name: "start_run",
            content: "Started run 11111111-2222-4333-8444-555555555577. It is running now, detached from you",
          },
        })}
      />,
    );
    const link = await screen.findByRole("link", { name: /Open run/ });
    expect(link).toHaveAttribute("href", "/workflows/runs/11111111-2222-4333-8444-555555555577");
    expect(screen.getByText("Fix flake")).toBeInTheDocument();
  });

  it("start_run that attached to an earlier start says so", async () => {
    renderWithRouter(
      <RunToolRenderer
        ctx={ctx({
          isCompleted: true,
          isExecuting: false,
          result: {
            name: "start_run",
            content: "This start was already done: the run is 11111111-2222-4333-8444-555555555577 (this call attached to it; nothing new was started).",
          },
        })}
      />,
    );
    expect(await screen.findByText(/already started/i)).toBeInTheDocument();
  });

  it("get_run links the run it read, from its input before the result arrives", async () => {
    renderWithRouter(<RunToolRenderer ctx={ctx({ toolName: "get_run", input: { run_id: "55555555-2222-4333-8444-555555555555" } })} />);
    expect(await screen.findByRole("link", { name: /Open run/ })).toHaveAttribute("href", "/workflows/runs/55555555-2222-4333-8444-555555555555");
  });

  it("get_run shows the run's title and state from the result", async () => {
    renderWithRouter(
      <RunToolRenderer
        ctx={ctx({
          toolName: "get_run",
          input: { run_id: "55555555-2222-4333-8444-555555555555" },
          isCompleted: true,
          isExecuting: false,
          result: {
            name: "get_run",
            content: "Run 55555555-2222-4333-8444-555555555555: Nightly\nState: failed\n",
          },
        })}
      />,
    );
    expect(await screen.findByText("Nightly")).toBeInTheDocument();
    expect(screen.getByText("failed")).toBeInTheDocument();
  });

  const started = "Started run 11111111-2222-4333-8444-555555555577. It is running now, detached from you";
  it.each([
    ["another server's tool of that name", { toolName: "mcp__other__start_run" }, started],
    ["another server's get_run", { toolName: "mcp__other__get_run", input: { run_id: "55555555-2222-4333-8444-555555555555" } }, "ok"],
    ["a sentence in the middle of the text", {}, `It said: ${started}`],
    ["an id that is no run id", {}, "Started run ../../settings. It is running now"],
    ["a viewer of a shared chat", { viewer: true }, started],
    ["a viewer, for get_run", { viewer: true, toolName: "get_run", input: { run_id: "55555555-2222-4333-8444-555555555555" } }, undefined],
  ] as const)("links no run from %s", async (_name, overrides, content) => {
    renderWithRouter(
      <RunToolRenderer
        ctx={ctx({ isCompleted: true, isExecuting: false, ...(content ? { result: { name: "start_run", content } } : {}), ...overrides })}
      />,
    );
    expect(await screen.findByTestId("run-tool-renderer")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("a failed start shows the error and no link", async () => {
    renderWithRouter(
      <RunToolRenderer
        ctx={ctx({
          isCompleted: true,
          isExecuting: false,
          hasFailed: true,
          result: { name: "start_run", content: "workflow is required", is_error: true },
        })}
      />,
    );
    expect(await screen.findByText("workflow is required")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });
});

describe("ToolContentArea routing for run tools", () => {
  it.each(["start_run", "get_run", "mcp__reliant__start_run"])("routes %s to the run renderer", async (toolName) => {
    renderWithRouter(<ToolContentArea ctx={ctx({ toolName, input: { run_id: "55555555-2222-4333-8444-555555555555" } })} />);
    expect(await screen.findByTestId("run-tool-renderer")).toBeInTheDocument();
  });

  it("does not route list_runs or control_run", async () => {
    renderWithRouter(<ToolContentArea ctx={ctx({ toolName: "list_runs", input: { limit: 5 } })} />);
    await screen.findByText(/limit/);
    expect(screen.queryByTestId("run-tool-renderer")).not.toBeInTheDocument();
  });
});
