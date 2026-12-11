// Copyright (c) 2026 Reliant Labs

/**
 * The bulk delete dialog: the typed confirmation, projects deleted at most
 * four at a time and quietly, apps one after another through their own
 * step-up (a live grant writes at once; a protected environment is reported,
 * not skipped), per-item results with Retry for what failed, and one refresh
 * when the run ends.
 */

import { useState, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import type { BulkTarget } from "@/services/projects/bulkDelete";

const state = vi.hoisted(() => ({
  deleteProject: vi.fn<(id: string, options?: { quiet?: boolean; deferReplacement?: boolean }) => Promise<void>>(),
  finishBatch: vi.fn(async () => {}),
  beginProjectDeletionBatch: vi.fn<(ids: string[]) => () => Promise<void>>(),
  /** How each app's flow behaves once it is started. */
  apps: {} as Record<string, "grant" | "protected" | "code">,
  invalidateApps: vi.fn(),
}));

vi.mock("@/store/projectStore", () => ({
  useProjectStore: (select: (s: Pick<typeof state, "deleteProject" | "beginProjectDeletionBatch">) => unknown) => select(state),
}));

// The app flow and its code step have their own tests (AppDeletion.test.tsx);
// here, only what the batch does with how each one ends.
vi.mock("@/hooks/forge-app-deletion-queries", () => ({
  invalidateAfterAppDeletionWrite: state.invalidateApps,
  useAppDeletionFlow: (project: string, _action: string, options: { onDone?: () => void; invalidate?: boolean }) => {
    const [flow, setFlow] = useState<{ state: { phase: string; notice?: null }; refusal: { kind: string } | null }>({ state: { phase: "closed" }, refusal: null });
    if (options.invalidate !== false) throw new Error("a batch's app flow must not refresh per app");
    return {
      ...flow,
      now: 0,
      grantUntil: null,
      proceed: () => {
        const how = state.apps[project];
        if (how === "grant") {
          setFlow({ state: { phase: "retrying" }, refusal: null });
          queueMicrotask(() => {
            setFlow({ state: { phase: "closed" }, refusal: null });
            options.onDone?.();
          });
        } else if (how === "protected") {
          setFlow({ state: { phase: "closed" }, refusal: { kind: "environment-step-up" } });
        } else {
          setFlow({ state: { phase: "intro", notice: null }, refusal: null });
        }
      },
      send: () => setFlow({ state: { phase: "entering" }, refusal: null }),
      submit: () => options.onDone?.(),
      reset: () => {},
    };
  },
}));
vi.mock("../../Forge/Overview/AppDeletion", () => ({
  CodeStep: ({ flow, project, onClose, cancelLabel }: { flow: { state: { phase: string }; submit: (c: string) => void }; project: string; onClose: () => void; cancelLabel: string }) => (
    <div data-testid="code-step" data-project={project} data-phase={flow.state.phase}>
      <button type="button" onClick={() => flow.submit("CODE")}>
        Confirm {project}
      </button>
      <button type="button" onClick={onClose}>
        {cancelLabel}
      </button>
    </div>
  ),
}));

import { BulkDeleteDialog } from "../BulkDeleteDialog";

const project = (id: string): BulkTarget => ({ key: id, name: id, kind: "project", id });
const app = (name: string): BulkTarget => ({ key: `app:${name}`, name, kind: "app", id: name });

function renderDialog(targets: BulkTarget[], extra: { onFinished?: (keys: string[]) => void; onClose?: () => void } = {}) {
  const client = new QueryClient();
  const invalidate = vi.spyOn(client, "invalidateQueries");
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  render(<BulkDeleteDialog open targets={targets} onClose={extra.onClose ?? vi.fn()} onFinished={extra.onFinished} />, { wrapper });
  return { invalidate };
}

function confirm(text: string) {
  fireEvent.change(screen.getByTestId("bulk-delete-confirm-input"), { target: { value: text } });
  fireEvent.click(screen.getByTestId("bulk-delete-proceed"));
}

const statusOf = (key: string) =>
  screen.getAllByTestId("bulk-delete-result").find((row) => row.getAttribute("data-key") === key)?.getAttribute("data-status");

beforeEach(() => {
  vi.clearAllMocks();
  state.apps = {};
  state.deleteProject.mockReset();
  state.beginProjectDeletionBatch.mockReturnValue(state.finishBatch);
});

describe("BulkDeleteDialog", () => {
  it("lists what is deleted, says what can be restored, and wants the count or 'delete' typed", () => {
    renderDialog([project("alpha"), project("beta"), app("ledger")]);
    expect(within(screen.getByTestId("bulk-delete-projects")).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["alpha", "beta"]);
    expect(within(screen.getByTestId("bulk-delete-apps")).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["ledger"]);
    const restore = screen.getByTestId("bulk-delete-restore");
    expect(restore).toHaveTextContent("purged after 7 days");
    expect(restore).toHaveTextContent("reliant project restore");
    expect(screen.getByTestId("bulk-delete-codes-note")).toHaveTextContent("one code");
    const proceed = screen.getByTestId("bulk-delete-proceed");
    expect(proceed).toHaveTextContent("Delete 3");
    expect(proceed).toBeDisabled();
    fireEvent.change(screen.getByTestId("bulk-delete-confirm-input"), { target: { value: "2" } });
    expect(proceed).toBeDisabled();
    fireEvent.change(screen.getByTestId("bulk-delete-confirm-input"), { target: { value: "3" } });
    expect(proceed).toBeEnabled();
    fireEvent.change(screen.getByTestId("bulk-delete-confirm-input"), { target: { value: "DELETE" } });
    expect(proceed).toBeEnabled();
    expect(state.deleteProject).not.toHaveBeenCalled();
  });

  it("deletes projects at most four at a time, quietly, and refreshes once at the end", async () => {
    let inFlight = 0;
    let peak = 0;
    const release: (() => void)[] = [];
    state.deleteProject.mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          inFlight += 1;
          peak = Math.max(peak, inFlight);
          release.push(() => {
            inFlight -= 1;
            resolve();
          });
        }),
    );
    const onFinished = vi.fn();
    const targets = Array.from({ length: 9 }, (_, i) => project(`p${i}`));
    const { invalidate } = renderDialog(targets, { onFinished });
    confirm("9");
    await waitFor(() => expect(state.deleteProject).toHaveBeenCalledTimes(4));
    expect(state.beginProjectDeletionBatch).toHaveBeenCalledWith(targets.map((t) => t.id));
    expect(state.finishBatch).not.toHaveBeenCalled();
    while (release.length > 0 || state.deleteProject.mock.calls.length < 9) {
      await act(async () => {
        release.shift()?.();
        await Promise.resolve();
      });
    }
    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(peak).toBe(4);
    expect(state.deleteProject.mock.calls.every(([, options]) => options?.quiet === true && options.deferReplacement === true)).toBe(true);
    expect(state.finishBatch).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("bulk-delete-summary")).toHaveTextContent("9 deleted");
    // One refresh for the whole batch: the project reads (catalog, projects, tags) and the groups.
    expect(invalidate).toHaveBeenCalledTimes(2);
    expect(state.invalidateApps).not.toHaveBeenCalled();
    expect(onFinished).toHaveBeenCalledWith(targets.map((t) => t.key));
  });

  it("reports a partial failure per item, and retries only what failed", async () => {
    state.deleteProject.mockImplementation(async (id: string) => {
      if (id === "beta") throw new Error("project not found");
    });
    const { invalidate } = renderDialog([project("alpha"), project("beta"), project("gamma")]);
    confirm("delete");
    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(screen.getByTestId("bulk-delete-summary")).toHaveTextContent("2 deleted, 1 failed: project not found");
    expect(statusOf("beta")).toBe("failed");
    expect(screen.getByTestId("bulk-delete-results")).toHaveTextContent("project not found");
    // Failures lead the list.
    expect(screen.getAllByTestId("bulk-delete-result")[0]).toHaveAttribute("data-key", "beta");

    state.deleteProject.mockClear();
    state.deleteProject.mockResolvedValue(undefined);
    invalidate.mockClear();
    fireEvent.click(screen.getByTestId("bulk-delete-retry"));
    await waitFor(() => expect(screen.getByTestId("bulk-delete-summary")).toHaveTextContent("3 deleted"));
    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(state.deleteProject.mock.calls.map(([id]) => id)).toEqual(["beta"]);
    expect(invalidate).toHaveBeenCalledTimes(2);
    expect(screen.queryByTestId("bulk-delete-retry")).not.toBeInTheDocument();
  });

  it("takes apps one at a time: a live grant writes at once, a protected environment fails with why, a code is asked for", async () => {
    state.apps = { cached: "grant", guarded: "protected", fresh: "code", later: "code" };
    renderDialog([app("cached"), app("guarded"), app("fresh"), app("later")]);
    confirm("4");

    // cached and guarded end on their own; fresh waits for its code.
    await waitFor(() => expect(screen.getByTestId("code-step")).toHaveAttribute("data-project", "fresh"));
    await waitFor(() => expect(screen.getByTestId("code-step")).toHaveAttribute("data-phase", "entering"));
    expect(screen.getByTestId("bulk-delete-app-step")).toHaveTextContent("App 3 of 4: fresh");
    expect(statusOf("app:cached")).toBe("deleted");
    expect(statusOf("app:guarded")).toBe("failed");
    expect(screen.getByTestId("bulk-delete-results")).toHaveTextContent("protected environments");

    fireEvent.click(screen.getByRole("button", { name: "Confirm fresh" }));
    await waitFor(() => expect(screen.getByTestId("code-step")).toHaveAttribute("data-project", "later"));
    fireEvent.click(screen.getByRole("button", { name: "Skip app" }));

    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(screen.getByTestId("bulk-delete-summary")).toHaveTextContent("2 deleted, 1 failed: It has protected environments");
    expect(screen.getByTestId("bulk-delete-summary")).toHaveTextContent("1 skipped");
    expect(state.invalidateApps).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("bulk-delete-retry")).toHaveTextContent("Retry 2 failed");
  });

  it("stops the apps still waiting when closed mid-run, and still refreshes", async () => {
    state.apps = { one: "code", two: "code" };
    const onClose = vi.fn();
    const { invalidate } = renderDialog([app("one"), app("two")], { onClose });
    confirm("2");
    await screen.findByTestId("code-step");
    fireEvent.click(screen.getByTestId("bulk-delete-stop"));
    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(statusOf("app:one")).toBe("skipped");
    expect(statusOf("app:two")).toBe("skipped");
    expect(invalidate).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByTestId("bulk-delete-close"));
    expect(onClose).toHaveBeenCalled();
  });
});
