// Copyright (c) 2026 Reliant Labs

/**
 * The bulk delete dialog: the typed confirmation, projects deleted at most
 * four at a time and quietly, apps under ONE code (the batch step-up) and
 * then deleted at most four at a time, each refusal that app's result (a
 * protected environment reported, not skipped); on a control plane without
 * the batch step-up, apps one after another through their own step-up (a
 * live grant writes at once). Per-item results with Retry for what failed,
 * and one refresh when the run ends.
 */

import { useState, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import type { BulkTarget } from "@/services/projects/bulkDelete";

const state = vi.hoisted(() => ({
  deleteProject: vi.fn<(id: string, options?: { quiet?: boolean; deferReplacement?: boolean }) => Promise<void>>(),
  finishBatch: vi.fn(async () => {}),
  beginProjectDeletionBatch: vi.fn<(ids: string[]) => () => Promise<void>>(),
  /** How each app's flow behaves once it is started. */
  apps: {} as Record<string, "grant" | "protected" | "code">,
  invalidateApps: vi.fn(),
  /** How the batch step-up answers Begin: a code, Unimplemented (an older control plane), or a refusal of the whole batch. */
  batch: "code" as "code" | "unsupported" | "refused",
  batchBegins: [] as string[][],
  /** ScheduleAppDeletion under a batch, per app: resolves, or rejects with the error. */
  scheduleInBatch: vi.fn<(project: string, batchId: string) => Promise<void>>(),
}));

vi.mock("@/store/projectStore", () => ({
  useProjectStore: (select: (s: Pick<typeof state, "deleteProject" | "beginProjectDeletionBatch">) => unknown) => select(state),
}));

// The app flow and its code step have their own tests (AppDeletion.test.tsx);
// here, only what the batch does with how each one ends.
vi.mock("@/hooks/forge-app-deletion-queries", () => ({
  invalidateAfterAppDeletionWrite: state.invalidateApps,
  useScheduleAppDeletionInBatch: () => state.scheduleInBatch,
  useAppBatchDeletionFlow: (
    projects: readonly string[],
    options: { onVerified: (batchId: string) => Promise<void>; onUnsupported: () => void; onRefused: (err: unknown) => void },
  ) => {
    const [phase, setPhase] = useState("closed");
    return {
      state: { phase, notice: null },
      now: 0,
      grantUntil: null,
      refusal: null,
      batchId: phase === "entering" ? "batch-1" : null,
      waitUntil: null,
      proceed: () => setPhase("intro"),
      send: () => {
        state.batchBegins.push([...projects]);
        if (state.batch === "unsupported") options.onUnsupported();
        else if (state.batch === "refused") options.onRefused(new ConnectError("app theirs", Code.NotFound));
        else setPhase("entering");
      },
      submit: () => {
        setPhase("retrying");
        void options.onVerified("batch-1").then(() => setPhase("closed"));
      },
      reset: () => {},
    };
  },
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
  CodeStep: ({
    flow,
    project,
    onClose,
    cancelLabel,
    subject,
  }: {
    flow: { state: { phase: string }; submit: (c: string) => void };
    project: string;
    onClose: () => void;
    cancelLabel: string;
    subject?: string;
  }) => (
    <div data-testid="code-step" data-project={project} data-subject={subject} data-phase={flow.state.phase}>
      <button type="button" onClick={() => flow.submit("CODE")}>
        Confirm {project}
      </button>
      <button type="button" onClick={onClose}>
        {cancelLabel}
      </button>
    </div>
  ),
}));

import { BulkDeleteDialog, forgetBatchStepUpSupport } from "../BulkDeleteDialog";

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
  state.batch = "code";
  state.batchBegins = [];
  state.scheduleInBatch.mockReset();
  state.scheduleInBatch.mockResolvedValue(undefined);
  forgetBatchStepUpSupport();
  state.beginProjectDeletionBatch.mockReturnValue(state.finishBatch);
});

describe("BulkDeleteDialog", () => {
  it("lists what is deleted, says what can be restored, and wants the count or 'delete' typed", () => {
    renderDialog([project("alpha"), project("beta"), app("ledger")]);
    expect(within(screen.getByTestId("bulk-delete-projects")).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["alpha", "beta"]);
    expect(within(screen.getByTestId("bulk-delete-apps")).getAllByRole("listitem").map((li) => li.textContent)).toEqual(["ledger"]);
    const restore = screen.getByTestId("bulk-delete-restore");
    expect(restore).toHaveTextContent("purged after 7 days");
    expect(restore).toHaveTextContent("If it has sign-in, its users' accounts go too.");
    // Projects: what goes with them, and where to restore one. No command.
    expect(restore).toHaveTextContent("The projects and their chats and automations leave every list now, and are deleted for good after 7 days.");
    expect(restore).toHaveTextContent("restore one from Recently deleted on the Projects page");
    expect(restore).not.toHaveTextContent("reliant project");
    expect(screen.getByTestId("bulk-delete-codes-note")).toHaveTextContent("needs a confirmation code");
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

  it("on a control plane without the batch step-up, takes apps one at a time: a live grant writes at once, a protected environment fails with why, a code is asked for", async () => {
    state.batch = "unsupported";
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
    state.batch = "unsupported";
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
  it("asks one code for every app, then deletes them at most four at a time under it, each refusal that app's", async () => {
    const names = ["a1", "a2", "a3", "a4", "a5", "guarded", "stale"];
    let inFlight = 0;
    let peak = 0;
    state.scheduleInBatch.mockImplementation(async (projectName: string, batchId: string) => {
      expect(batchId).toBe("batch-1");
      inFlight += 1;
      peak = Math.max(peak, inFlight);
      await new Promise((resolve) => setTimeout(resolve, 1));
      inFlight -= 1;
      if (projectName === "guarded") throw new ConnectError("protected", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "step_up_required" }));
      if (projectName === "stale") {
        throw new ConnectError("not covered", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "app_batch_step_up_required" }));
      }
    });
    renderDialog(names.map(app));
    expect(screen.getByTestId("bulk-delete-codes-note")).toHaveTextContent("One confirmation code, emailed to you, covers all 7 apps.");
    confirm("7");

    // One code step for the whole batch, and one Begin naming every app.
    const step = await screen.findByTestId("code-step");
    expect(screen.getAllByTestId("code-step")).toHaveLength(1);
    expect(step).toHaveAttribute("data-subject", "these 7 apps");
    await waitFor(() => expect(step).toHaveAttribute("data-phase", "entering"));
    expect(state.batchBegins).toEqual([names]);
    fireEvent.click(screen.getByRole("button", { name: /^Confirm / }));

    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(state.scheduleInBatch.mock.calls.map(([n]) => n).sort()).toEqual([...names].sort());
    expect(peak).toBeLessThanOrEqual(4);
    expect(peak).toBeGreaterThan(1);
    expect(statusOf("app:a1")).toBe("deleted");
    expect(statusOf("app:guarded")).toBe("failed");
    expect(statusOf("app:stale")).toBe("failed");
    const results = screen.getByTestId("bulk-delete-results");
    expect(results).toHaveTextContent("protected environments");
    expect(results).toHaveTextContent("no longer covers it");
    expect(screen.getByTestId("bulk-delete-summary")).toHaveTextContent("5 deleted, 2 failed");
    expect(state.invalidateApps).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("bulk-delete-retry")).toHaveTextContent("Retry 2 failed");
  });

  it("falls back to one code per app when the control plane has no batch step-up, and remembers it", async () => {
    state.batch = "unsupported";
    state.apps = { one: "code", two: "code" };
    renderDialog([app("one"), app("two")]);
    confirm("2");
    await waitFor(() => expect(screen.getByTestId("code-step")).toHaveAttribute("data-project", "one"));
    expect(screen.getByTestId("code-step")).not.toHaveAttribute("data-subject");
    expect(state.batchBegins).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Confirm one" }));
    await waitFor(() => expect(screen.getByTestId("code-step")).toHaveAttribute("data-project", "two"));
    fireEvent.click(screen.getByRole("button", { name: "Confirm two" }));
    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(screen.getByTestId("bulk-delete-summary")).toHaveTextContent("2 deleted");
    expect(state.scheduleInBatch).not.toHaveBeenCalled();
  });

  it("fails every app with why when the whole batch is refused before a code is sent", async () => {
    state.batch = "refused";
    renderDialog([app("mine"), app("theirs")]);
    confirm("2");
    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(statusOf("app:mine")).toBe("failed");
    expect(statusOf("app:theirs")).toBe("failed");
    expect(screen.getByTestId("bulk-delete-results")).toHaveTextContent("app theirs");
    expect(state.scheduleInBatch).not.toHaveBeenCalled();
  });

  it("skips every app of the batch when its code is not entered", async () => {
    renderDialog([app("one"), app("two"), project("p")]);
    state.deleteProject.mockResolvedValue(undefined);
    confirm("3");
    await screen.findByTestId("code-step");
    fireEvent.click(screen.getByRole("button", { name: "Skip apps" }));
    await waitFor(() => expect(screen.getByTestId("bulk-delete-dialog")).toHaveAttribute("data-phase", "done"));
    expect(statusOf("app:one")).toBe("skipped");
    expect(statusOf("app:two")).toBe("skipped");
    expect(statusOf("p")).toBe("deleted");
    expect(screen.getByTestId("bulk-delete-summary")).toHaveTextContent("1 deleted, 2 skipped");
  });
});
